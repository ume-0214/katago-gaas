package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// API は vast.ai の REST API の呼び出し。どの呼び出しにも制限時間を付ける。
type API struct {
	Base string
	Key  string
	HC   *http.Client
	cfg  *Config
}

func newAPI(cfg *Config) *API {
	return &API{Base: cfg.APIBase, Key: cfg.APIKey, HC: &http.Client{}, cfg: cfg}
}

func (a *API) SetKey(key string) { a.Key = key }

// Instance は一覧・個別取得の応答のうち、このプログラムが使う項目。
// ID はサービスによって数値のことも文字列のこともあるので、文字列で持つ。
// json の名前は vast.ai の応答のもの。ほかのサービスでは、応答から読み替えて入れる。
type Instance struct {
	ID             string          `json:"-"`
	Label          string          `json:"label"`
	ActualStatus   string          `json:"actual_status"`
	IntendedStatus string          `json:"intended_status"`
	StorageCost    float64         `json:"storage_cost"`
	DiskSpace      float64         `json:"disk_space"`
	PublicIP       string          `json:"public_ipaddr"`
	StatusMsg      string          `json:"status_msg"`
	Ports          json.RawMessage `json:"ports"`
	DphTotal       float64         `json:"dph_total"` // 動作中の1時間あたりの料金(ドル)
	GPUName        string          `json:"gpu_name"`
	Geolocation    string          `json:"geolocation"`
	SSHPort        int             `json:"-"` // SSH の外側のポート番号が分かっているとき(Ports より優先)
}

// vastInstance は vast.ai の応答1台分(ID が数値で届く)。
type vastInstance struct {
	Instance
	NumID int64 `json:"id"`
}

func (v *vastInstance) instance() Instance {
	i := v.Instance
	i.ID = strconv.FormatInt(v.NumID, 10)
	return i
}

func (i *Instance) actual() string {
	if i.ActualStatus == "" {
		return "unknown"
	}
	return i.ActualStatus
}

func (i *Instance) intended() string {
	if i.IntendedStatus == "" {
		return "unknown"
	}
	return i.IntendedStatus
}

// stopped は「停止済み」(GPU の課金が止まり、ディスク料金だけ掛かる状態)かどうか。
func (i *Instance) stopped() bool {
	return i.ActualStatus == "exited" && i.IntendedStatus == "stopped"
}

func (i *Instance) monthlyDisk() float64 { return i.StorageCost * i.DiskSpace }

// sshPort は SSH(コンテナの 22 番)に割り当てられた外側のポート番号。無ければ 0。
func (i *Instance) sshPort() int {
	if i.SSHPort > 0 && i.SSHPort <= 65535 {
		return i.SSHPort
	}
	if len(i.Ports) == 0 {
		return 0
	}
	var ports map[string][]struct {
		HostPort json.RawMessage `json:"HostPort"`
	}
	if json.Unmarshal(i.Ports, &ports) != nil {
		return 0
	}
	list := ports["22/tcp"]
	if len(list) == 0 {
		return 0
	}
	s := strings.Trim(string(list[0].HostPort), `"`)
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 || n > 65535 {
		return 0
	}
	return n
}

// Offer は検索結果のうち、このプログラムが使う項目。
// MachineID は貸し出し元のマシン(使えなかったマシンを避けるのに使う)。無いサービスでは空。
type Offer struct {
	ID          string  `json:"-"`
	MachineID   string  `json:"-"`
	GPUName     string  `json:"gpu_name"`
	DphTotal    float64 `json:"dph_total"`
	Geolocation string  `json:"geolocation"`
	StorageCost float64 `json:"storage_cost"`
}

// vastOffer は vast.ai の検索結果1件分(ID が数値で届く)。
type vastOffer struct {
	Offer
	NumID      int64 `json:"id"`
	NumMachine int64 `json:"machine_id"`
}

// httpCall は API を1回呼ぶ。API キーを付け、全体に制限時間を付ける。hdr は応答のヘッダー。
func httpCall(ctx context.Context, hc *http.Client, timeout time.Duration, key, method, u string, body any) (st int, data []byte, hdr http.Header, err error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("User-Agent", "katago-gaas/"+version)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := hc.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	data, err = io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return resp.StatusCode, nil, resp.Header, err
	}
	return resp.StatusCode, data, resp.Header, nil
}

func (a *API) call(ctx context.Context, timeout time.Duration, method, path string, q url.Values, body any) (int, []byte, error) {
	u := a.Base + path
	if q != nil {
		u += "?" + q.Encode()
	}
	st, data, _, err := httpCall(ctx, a.HC, a.cfg.op(timeout), a.Key, method, u, body)
	return st, data, err
}

// ListInstances は自分のインスタンスをすべて返す(ページをまたいで集める)。
func (a *API) ListInstances(ctx context.Context, timeout time.Duration) ([]Instance, error) {
	q := url.Values{
		"select_filters": {"{}"},
		"order_by":       {`[{"col": "id", "dir": "asc"}]`},
		"limit":          {"25"},
	}
	var all []Instance
	for page := 0; page < 40; page++ {
		st, data, err := a.call(ctx, timeout, http.MethodGet, "/v1/instances/", q, nil)
		if err != nil {
			return nil, err
		}
		if st != http.StatusOK {
			return nil, fmt.Errorf("一覧の取得に失敗しました (HTTP %d)", st)
		}
		var r struct {
			Success   *bool           `json:"success"`
			Instances *[]vastInstance `json:"instances"`
			NextToken json.RawMessage `json:"next_token"`
		}
		if err := json.Unmarshal(data, &r); err != nil {
			return nil, fmt.Errorf("一覧の応答を読めません: %w", err)
		}
		if r.Instances == nil || (r.Success != nil && !*r.Success) {
			return nil, errors.New("一覧の応答が想定と違います")
		}
		for n := range *r.Instances {
			all = append(all, (*r.Instances)[n].instance())
		}
		tok := strings.TrimSpace(string(r.NextToken))
		if tok == "" || tok == "null" || tok == `""` {
			return all, nil
		}
		var s string
		if json.Unmarshal(r.NextToken, &s) == nil {
			tok = s
		}
		q.Set("after_token", tok)
	}
	return nil, errors.New("一覧のページが多すぎます")
}

// ShowInstance は1台の状態を返す。存在しなければ (nil, nil)。
func (a *API) ShowInstance(ctx context.Context, timeout time.Duration, id string) (*Instance, error) {
	if !reVastID.MatchString(id) {
		return nil, fmt.Errorf("インスタンスの ID が正しくありません: %s", id)
	}
	st, data, err := a.call(ctx, timeout, http.MethodGet, "/v0/instances/"+id+"/", url.Values{"owner": {"me"}}, nil)
	if err != nil {
		return nil, err
	}
	if st != http.StatusOK {
		return nil, fmt.Errorf("状態の取得に失敗しました (HTTP %d)", st)
	}
	var r struct {
		Instances *vastInstance `json:"instances"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("状態の応答を読めません: %w", err)
	}
	if r.Instances == nil {
		return nil, nil
	}
	i := r.Instances.instance()
	return &i, nil
}

// reVastID は vast.ai の ID の形(数値)。API のパスに入れる前に確かめる。
var reVastID = regexp.MustCompile(`^[0-9]{1,19}$`)

func successReply(st int, data []byte) error {
	var r struct {
		Success bool   `json:"success"`
		Msg     string `json:"msg"`
	}
	_ = json.Unmarshal(data, &r)
	if st == http.StatusOK && r.Success {
		return nil
	}
	return fmt.Errorf("HTTP %d %s", st, r.Msg)
}

// SetState は停止("stopped")または起動("running")を要求する。要求が受け付けられたら nil。
// 起動を断られたとき(GPU が他の利用者に使われているとき)は errStartRefused を含むエラーを返す。
func (a *API) SetState(ctx context.Context, timeout time.Duration, id, state string) error {
	if !reVastID.MatchString(id) {
		return fmt.Errorf("インスタンスの ID が正しくありません: %s", id)
	}
	st, data, err := a.call(ctx, timeout, http.MethodPut, "/v0/instances/"+id+"/", nil, map[string]string{"state": state})
	if err != nil {
		return err
	}
	if state == "running" && startQueued(data) {
		return fmt.Errorf("%w: %s", errStartRefused, summarizeReply(st, data))
	}
	return successReply(st, data)
}

// startQueued は、起動の要求への応答が「GPU が空いていないので順番待ちにした」かどうか。
// vast.ai は、停止中のインスタンスの GPU が他の利用者に使われていると、HTTP 200 で
// {"success": false, "error": "resources_unavailable", "msg": "... state change queued."} を返す(2026 年 12 月の実測)。
// インスタンスの状態は停止中のままで、GPU が空いたときにひとりでに起動する。
func startQueued(data []byte) bool {
	var r struct {
		Success *bool  `json:"success"`
		Error   string `json:"error"`
	}
	if json.Unmarshal(data, &r) != nil {
		return false
	}
	return r.Success != nil && !*r.Success && r.Error == "resources_unavailable"
}

// Destroy は破棄を要求する。
func (a *API) Destroy(ctx context.Context, timeout time.Duration, id string) error {
	if !reVastID.MatchString(id) {
		return fmt.Errorf("インスタンスの ID が正しくありません: %s", id)
	}
	st, data, err := a.call(ctx, timeout, http.MethodDelete, "/v0/instances/"+id+"/", nil, map[string]string{})
	if err != nil {
		return err
	}
	return successReply(st, data)
}

// SearchOffers は条件に合う貸し出し候補を返す。
func (a *API) SearchOffers(ctx context.Context, timeout time.Duration) ([]Offer, error) {
	c := a.cfg
	disk := strconv.Itoa(c.DiskGB)
	body := map[string]any{
		"verified":          map[string]any{"eq": true},
		"external":          map[string]any{"eq": false},
		"rentable":          map[string]any{"eq": true},
		"gpu_name":          map[string]any{"in": c.GPUNames},
		"num_gpus":          map[string]any{"eq": "1"},
		"reliability":       map[string]any{"gt": "0.99"},
		"disk_space":        map[string]any{"gte": disk},
		"inet_down":         map[string]any{"gte": "200"},
		"direct_port_count": map[string]any{"gte": "1"},
		"cuda_max_good":     map[string]any{"gte": "12.8"},
		"dph_total":         map[string]any{"lte": c.MaxPrice},
		"storage_cost":      map[string]any{"lte": c.MaxStoragePrice},
		"cpu_arch":          map[string]any{"in": []string{"amd64"}}, // KataGo の配布物が x64 用なので
		"order":             [][]string{{"dph_total", "asc"}},
		"type":              "on-demand",
		"allocated_storage": float64(c.DiskGB),
	}
	if len(c.ExcludeCountries) > 0 {
		body["geolocation"] = map[string]any{"notin": c.ExcludeCountries}
	}
	st, data, err := a.call(ctx, timeout, http.MethodPost, "/v0/bundles/", nil, body)
	if err != nil {
		return nil, err
	}
	if st != http.StatusOK {
		return nil, fmt.Errorf("検索に失敗しました (HTTP %d)", st)
	}
	var r struct {
		Offers *[]vastOffer `json:"offers"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("検索の応答を読めません: %w", err)
	}
	if r.Offers == nil {
		return nil, errors.New("検索の応答が想定と違います")
	}
	offers := make([]Offer, 0, len(*r.Offers))
	for _, v := range *r.Offers {
		o := v.Offer
		o.ID = strconv.FormatInt(v.NumID, 10)
		o.MachineID = strconv.FormatInt(v.NumMachine, 10)
		offers = append(offers, o)
	}
	return offers, nil
}

// 借りる要求の結果の3通り。
const (
	createOK      = "ok"      // 借りられた
	createRefused = "refused" // はっきり断られた(借りられていない)
	createUnknown = "unknown" // 分からない(借りられているかもしれない)
)

// classifyCreate は借りる要求の応答を3通りに分ける。
// はっきり断られたと言えるのは、応答が JSON として読めて、HTTP 4xx か success が false のときだけ。
// 通信の失敗・5xx・読めない応答は「分からない」(借りられているかもしれない)とする。
func classifyCreate(st int, data []byte, err error) (verdict string, id string) {
	if err != nil {
		return createUnknown, ""
	}
	var r struct {
		Success     *bool           `json:"success"`
		NewContract json.RawMessage `json:"new_contract"`
	}
	parsed := json.Unmarshal(data, &r) == nil && strings.HasPrefix(strings.TrimSpace(string(data)), "{")
	if parsed && st >= 200 && st < 300 && r.Success != nil && *r.Success {
		if n, err := strconv.ParseInt(strings.Trim(string(r.NewContract), `"`), 10, 64); err == nil && n > 0 {
			return createOK, strconv.FormatInt(n, 10)
		}
		return createUnknown, ""
	}
	if parsed && st >= 400 && st < 500 {
		return createRefused, ""
	}
	if parsed && st >= 200 && st < 300 && r.Success != nil && !*r.Success {
		return createRefused, ""
	}
	return createUnknown, ""
}

// Create は候補 offerID を借りる要求を出す。raw は応答(記録用)。
func (a *API) Create(ctx context.Context, timeout time.Duration, offerID, onstart string) (verdict, id, raw string) {
	c := a.cfg
	if !reVastID.MatchString(offerID) {
		return createRefused, "", "候補の ID が正しくありません: " + offerID
	}
	body := map[string]any{
		"client_id":        "me",
		"image":            c.Image,
		"env":              map[string]string{},
		"price":            nil,
		"disk":             float64(c.DiskGB),
		"label":            c.Label,
		"extra":            nil,
		"onstart":          onstart,
		"image_login":      nil,
		"python_utf8":      false,
		"lang_utf8":        false,
		"use_jupyter_lab":  false,
		"jupyter_dir":      nil,
		"force":            false,
		"cancel_unavail":   true,
		"template_hash_id": nil,
		"user":             nil,
		"runtype":          "ssh_direc ssh_proxy",
	}
	st, data, err := a.call(ctx, timeout, http.MethodPut, "/v0/asks/"+offerID+"/", nil, body)
	verdict, id = classifyCreate(st, data, err)
	raw = summarizeReply(st, data)
	if err != nil {
		raw += " error: " + err.Error()
	}
	return verdict, id, raw
}

// Credit は残高(ドル)を返す。
func (a *API) Credit(ctx context.Context, timeout time.Duration) (float64, error) {
	st, data, err := a.call(ctx, timeout, http.MethodGet, "/v0/users/current", nil, nil)
	if err != nil {
		return 0, err
	}
	if st != http.StatusOK {
		return 0, fmt.Errorf("HTTP %d", st)
	}
	var r struct {
		Credit *float64 `json:"credit"`
	}
	if err := json.Unmarshal(data, &r); err != nil || r.Credit == nil {
		return 0, errors.New("残高の応答を読めません")
	}
	return *r.Credit, nil
}

// CheckKey は、いまの API キーで残高を取得できるか確かめる(初期設定で使う)。
// キーが受け付けられなければ errBadKey、通信の失敗などはそれ以外のエラー。
func (a *API) CheckKey(ctx context.Context, timeout time.Duration) (credit float64, err error) {
	st, data, err := a.call(ctx, timeout, http.MethodGet, "/v0/users/current", nil, nil)
	if err != nil {
		return 0, err
	}
	if st == http.StatusUnauthorized || st == http.StatusForbidden {
		return 0, errBadKey
	}
	if st < 200 || st >= 300 {
		return 0, fmt.Errorf("HTTP %d", st)
	}
	var r struct {
		Credit *float64 `json:"credit"`
	}
	if err := json.Unmarshal(data, &r); err != nil || r.Credit == nil {
		return 0, errors.New("残高の応答を読めません")
	}
	return *r.Credit, nil
}

// SSHKey は vast.ai のアカウントに登録された SSH 公開鍵。
type SSHKey struct {
	ID        int64  `json:"id"`
	PublicKey string `json:"public_key"`
}

// ListSSHKeys はアカウントに登録された SSH 公開鍵の一覧を返す。
func (a *API) ListSSHKeys(ctx context.Context, timeout time.Duration) ([]SSHKey, error) {
	st, data, err := a.call(ctx, timeout, http.MethodGet, "/v0/ssh/", nil, nil)
	if err != nil {
		return nil, err
	}
	if st < 200 || st >= 300 {
		return nil, fmt.Errorf("HTTP %d", st)
	}
	var keys []SSHKey
	if err := json.Unmarshal(data, &keys); err != nil {
		return nil, errors.New("SSH 鍵の一覧の応答を読めません")
	}
	return keys, nil
}

// AddSSHKey は SSH 公開鍵をアカウントに登録する。
func (a *API) AddSSHKey(ctx context.Context, timeout time.Duration, publicKey string) error {
	// 続けて呼ぶと「頻度が高すぎる」(HTTP 429)と断られることがあるので、少し待ってやり直す。
	for n := 0; ; n++ {
		st, data, err := a.call(ctx, timeout, http.MethodPost, "/v0/ssh/", nil, map[string]any{"ssh_key": publicKey})
		if err != nil {
			return err
		}
		if st == http.StatusTooManyRequests && n < 3 {
			if !sleepCtx(ctx, a.cfg.wait(3*time.Second)) {
				return ctx.Err()
			}
			continue
		}
		if st < 200 || st >= 300 {
			return fmt.Errorf("%s", summarizeReply(st, data))
		}
		return nil
	}
}

// summarizeReply は応答を記録・表示用に要約する。成否に関わる項目だけを取り出し、
// それ以外(鍵など)は含めない。JSON として読めない本文は大きさだけを記す。
func summarizeReply(st int, data []byte) string {
	var m map[string]json.RawMessage
	if json.Unmarshal(data, &m) != nil || m == nil {
		return fmt.Sprintf("HTTP %d (本文 %d バイト、JSON として読めません)", st, len(data))
	}
	out := fmt.Sprintf("HTTP %d", st)
	for _, k := range []string{"success", "error", "msg", "new_contract"} {
		if v, ok := m[k]; ok {
			out += fmt.Sprintf(" %s=%s", k, truncate(redactKeys(string(v)), 300))
		}
	}
	return out
}

var reKeyValue = regexp.MustCompile(`("[^"]*(?i:key|token|secret|password)[^"]*"\s*:\s*)"[^"]*"`)

// redactKeys は応答に含まれる鍵やトークンの値を伏せる(記録・表示用)。
func redactKeys(s string) string { return reKeyValue.ReplaceAllString(s, `${1}"REDACTED"`) }

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}
