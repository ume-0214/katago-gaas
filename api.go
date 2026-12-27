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

// Instance は一覧・個別取得の応答のうち、このプログラムが使う項目。
type Instance struct {
	ID             int64           `json:"id"`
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
type Offer struct {
	ID          int64   `json:"id"`
	MachineID   int64   `json:"machine_id"`
	GPUName     string  `json:"gpu_name"`
	DphTotal    float64 `json:"dph_total"`
	Geolocation string  `json:"geolocation"`
	StorageCost float64 `json:"storage_cost"`
}

func (a *API) call(ctx context.Context, timeout time.Duration, method, path string, q url.Values, body any) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, a.cfg.op(timeout))
	defer cancel()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		rd = bytes.NewReader(b)
	}
	u := a.Base + path
	if q != nil {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+a.Key)
	req.Header.Set("User-Agent", "katago-gaas/"+version)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := a.HC.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, data, nil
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
			Instances *[]Instance     `json:"instances"`
			NextToken json.RawMessage `json:"next_token"`
		}
		if err := json.Unmarshal(data, &r); err != nil {
			return nil, fmt.Errorf("一覧の応答を読めません: %w", err)
		}
		if r.Instances == nil || (r.Success != nil && !*r.Success) {
			return nil, errors.New("一覧の応答が想定と違います")
		}
		all = append(all, *r.Instances...)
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
func (a *API) ShowInstance(ctx context.Context, timeout time.Duration, id int64) (*Instance, error) {
	st, data, err := a.call(ctx, timeout, http.MethodGet, fmt.Sprintf("/v0/instances/%d/", id), url.Values{"owner": {"me"}}, nil)
	if err != nil {
		return nil, err
	}
	if st != http.StatusOK {
		return nil, fmt.Errorf("状態の取得に失敗しました (HTTP %d)", st)
	}
	var r struct {
		Instances *Instance `json:"instances"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("状態の応答を読めません: %w", err)
	}
	return r.Instances, nil
}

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
func (a *API) SetState(ctx context.Context, timeout time.Duration, id int64, state string) error {
	st, data, err := a.call(ctx, timeout, http.MethodPut, fmt.Sprintf("/v0/instances/%d/", id), nil, map[string]string{"state": state})
	if err != nil {
		return err
	}
	return successReply(st, data)
}

// Destroy は破棄を要求する。
func (a *API) Destroy(ctx context.Context, timeout time.Duration, id int64) error {
	st, data, err := a.call(ctx, timeout, http.MethodDelete, fmt.Sprintf("/v0/instances/%d/", id), nil, map[string]string{})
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
		Offers *[]Offer `json:"offers"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("検索の応答を読めません: %w", err)
	}
	if r.Offers == nil {
		return nil, errors.New("検索の応答が想定と違います")
	}
	return *r.Offers, nil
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
func classifyCreate(st int, data []byte, err error) (verdict string, id int64) {
	if err != nil {
		return createUnknown, 0
	}
	var r struct {
		Success     *bool           `json:"success"`
		NewContract json.RawMessage `json:"new_contract"`
	}
	parsed := json.Unmarshal(data, &r) == nil && strings.HasPrefix(strings.TrimSpace(string(data)), "{")
	if parsed && st >= 200 && st < 300 && r.Success != nil && *r.Success {
		if n, err := strconv.ParseInt(strings.Trim(string(r.NewContract), `"`), 10, 64); err == nil && n > 0 {
			return createOK, n
		}
		return createUnknown, 0
	}
	if parsed && st >= 400 && st < 500 {
		return createRefused, 0
	}
	if parsed && st >= 200 && st < 300 && r.Success != nil && !*r.Success {
		return createRefused, 0
	}
	return createUnknown, 0
}

// Create は候補 offerID を借りる要求を出す。raw は応答(記録用)。
func (a *API) Create(ctx context.Context, timeout time.Duration, offerID int64, onstart string) (verdict string, id int64, raw string) {
	c := a.cfg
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
	st, data, err := a.call(ctx, timeout, http.MethodPut, fmt.Sprintf("/v0/asks/%d/", offerID), nil, body)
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

// errBadKey は「API キーが受け付けられなかった」ことを表す。
var errBadKey = errors.New("API キーが受け付けられませんでした")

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
