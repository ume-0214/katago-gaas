package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// RunPod は RunPod の REST API(v2)の呼び出し。Secure Cloud の Pod だけを扱う。
// どの呼び出しにも制限時間を付ける。
type RunPod struct {
	Base string
	Key  string
	HC   *http.Client
	cfg  *Config

	mu       sync.Mutex
	noOffers string // 直前の SearchOffers で候補が無かった理由
	noStock  bool   // 直前の SearchOffers か借りる要求が、空きが無いという理由で終わった
}

func newRunPod(cfg *Config) *RunPod {
	return &RunPod{Base: cfg.APIBase, Key: cfg.APIKey, HC: &http.Client{}, cfg: cfg}
}

func (r *RunPod) SetKey(key string) { r.Key = key }

const (
	// rpContainerDiskGB はコンテナのディスクの容量(GB)。停止のたびに消えるので、KataGo は置かない。
	rpContainerDiskGB = 10
	// rpVolumePath は、停止しても残るボリュームの場所。KataGo はここに置く。
	rpVolumePath = "/workspace"
	// rpStoppedVolumePrice は、停止中のボリュームの料金(ドル/GB・月)。2026 年 12 月の料金表の値。
	rpStoppedVolumePrice = 0.20
)

// rePodID は Pod の ID の形。API のパスに入れる前に確かめる。
var rePodID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func (r *RunPod) call(ctx context.Context, timeout time.Duration, method, path string, q url.Values, body any) (int, []byte, http.Header, error) {
	u := r.Base + path
	if q != nil {
		u += "?" + q.Encode()
	}
	return httpCall(ctx, r.HC, r.cfg.op(timeout), r.Key, method, u, body)
}

// rpPod は Pod の応答のうち、このプログラムが使う項目。
type rpPod struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	Status       string  `json:"status"`
	Cost         float64 `json:"cost"`
	DataCenterID string  `json:"dataCenterId"`
	StartedAt    string  `json:"startedAt"`
	GPU          *struct {
		ID string `json:"id"`
	} `json:"gpu"`
	Mounts *struct {
		Persistent *struct {
			Size float64 `json:"size"`
		} `json:"persistent"`
	} `json:"mounts"`
	SSH *struct {
		Direct *struct {
			Host string `json:"host"`
			Port int    `json:"port"`
		} `json:"direct"`
	} `json:"ssh"`
	Runtime *struct {
		Uptime float64 `json:"uptime"`
	} `json:"runtime"`
}

// rpGPUName は GPU の ID("NVIDIA GeForce RTX 4090")を、画面や設定で使う名前("RTX 4090")にする。
func rpGPUName(id string) string {
	return strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(id), "NVIDIA "), "GeForce ")
}

// instance は Pod の応答を、サービスに共通の形に読み替える。serverNow は応答の時刻(分からなければゼロ)。
// 破棄済み(TERMINATED)なら ok = false。
func (p *rpPod) instance(serverNow time.Time) (inst Instance, ok bool) {
	inst = Instance{
		ID:          p.ID,
		Label:       p.Name,
		DphTotal:    p.Cost,
		Geolocation: p.DataCenterID,
		StorageCost: rpStoppedVolumePrice,
	}
	if p.GPU != nil {
		inst.GPUName = rpGPUName(p.GPU.ID)
	}
	if p.Mounts != nil && p.Mounts.Persistent != nil {
		inst.DiskSpace = p.Mounts.Persistent.Size
	}
	switch st := strings.ToUpper(strings.TrimSpace(p.Status)); st {
	case "TERMINATED":
		return inst, false
	case "RUNNING":
		inst.ActualStatus, inst.IntendedStatus = "running", "running"
	case "EXITED":
		inst.ActualStatus, inst.IntendedStatus = "exited", "stopped"
	case "PROVISIONING", "STARTING":
		inst.ActualStatus, inst.IntendedStatus = "loading", "running"
	default:
		inst.ActualStatus = strings.ToLower(st) // ERROR など。使えない状態として扱われる
	}
	if inst.ActualStatus == "running" && p.SSH != nil && p.SSH.Direct != nil && !p.staleRuntime(serverNow) {
		inst.PublicIP, inst.SSHPort = p.SSH.Direct.Host, p.SSH.Direct.Port
	}
	return inst, true
}

// staleRuntime は、応答の接続先が前回の起動のときのものかどうか。
// 再開した直後の数秒間、API は前回の接続先(もう使えないポート)を返す(2026 年 12 月の実測)。
// そのときは稼働時間も前回のままなので、「起動を要求してからの時間」より長ければ前回のものと判断する。
func (p *rpPod) staleRuntime(serverNow time.Time) bool {
	if p.Runtime == nil || serverNow.IsZero() {
		return false
	}
	started, err := time.Parse(time.RFC3339Nano, p.StartedAt)
	if err != nil {
		return false
	}
	return p.Runtime.Uptime > serverNow.Sub(started).Seconds()+5
}

// serverTime は応答の Date ヘッダーの時刻(無ければゼロ)。手元の時計のずれに左右されないように使う。
func serverTime(h http.Header) time.Time {
	t, err := http.ParseTime(h.Get("Date"))
	if err != nil {
		return time.Time{}
	}
	return t
}

// rpSummary は応答を記録・表示用に要約する。成否に関わる項目だけを取り出し、それ以外(公開鍵など)は含めない。
func rpSummary(st int, data []byte) string {
	var m map[string]json.RawMessage
	if json.Unmarshal(data, &m) != nil || m == nil {
		return trf("HTTP %d (本文 %d バイト、JSON として読めません)", st, len(data))
	}
	out := fmt.Sprintf("HTTP %d", st)
	for _, k := range []string{"title", "detail", "code", "id", "status"} {
		if v, ok := m[k]; ok {
			out += fmt.Sprintf(" %s=%s", k, truncate(redactKeys(string(v)), 300))
		}
	}
	return out
}

// ListInstances は自分の Pod をすべて返す(ページをまたいで集める)。
// 一覧には SSH の接続先が入らない(接続先は ShowInstance で取る)。
func (r *RunPod) ListInstances(ctx context.Context, timeout time.Duration) ([]Instance, error) {
	q := url.Values{"limit": {"100"}}
	var all []Instance
	for page := 0; page < 40; page++ {
		st, data, hdr, err := r.call(ctx, timeout, http.MethodGet, "/v2/pods", q, nil)
		if err != nil {
			return nil, err
		}
		if st != http.StatusOK {
			return nil, errf("一覧の取得に失敗しました (HTTP %d)", st)
		}
		var res struct {
			Pods       *[]rpPod `json:"pods"`
			Pagination struct {
				NextCursor  *string `json:"nextCursor"`
				HasNextPage bool    `json:"hasNextPage"`
			} `json:"pagination"`
		}
		if err := json.Unmarshal(data, &res); err != nil {
			return nil, errf("一覧の応答を読めません: %w", err)
		}
		if res.Pods == nil {
			return nil, errors.New(tr("一覧の応答が想定と違います"))
		}
		now := serverTime(hdr)
		for n := range *res.Pods {
			if inst, ok := (*res.Pods)[n].instance(now); ok {
				all = append(all, inst)
			}
		}
		if !res.Pagination.HasNextPage || res.Pagination.NextCursor == nil || *res.Pagination.NextCursor == "" {
			return all, nil
		}
		q.Set("cursor", *res.Pagination.NextCursor)
	}
	return nil, errors.New(tr("一覧のページが多すぎます"))
}

// ShowInstance は1台の状態を返す。存在しなければ (nil, nil)。
func (r *RunPod) ShowInstance(ctx context.Context, timeout time.Duration, id string) (*Instance, error) {
	if !rePodID.MatchString(id) {
		return nil, errf("インスタンスの ID が正しくありません: %s", id)
	}
	st, data, hdr, err := r.call(ctx, timeout, http.MethodGet, "/v2/pods/"+id, nil, nil)
	if err != nil {
		return nil, err
	}
	if st == http.StatusNotFound {
		return nil, nil
	}
	if st != http.StatusOK {
		return nil, errf("状態の取得に失敗しました (HTTP %d)", st)
	}
	var p rpPod
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, errf("状態の応答を読めません: %w", err)
	}
	if p.ID == "" {
		return nil, errors.New(tr("状態の応答が想定と違います"))
	}
	inst, ok := p.instance(serverTime(hdr))
	if !ok {
		return nil, nil
	}
	return &inst, nil
}

// SetState は停止("stopped")または起動("running")を要求する。要求が受け付けられたら nil。
// 起動が HTTP 400 で断られたとき(GPU が他の利用者に使われているとき)は errStartRefused、
// HTTP 402 のとき(残高が足りないとき)は errNoFunds を含むエラーを返す。
func (r *RunPod) SetState(ctx context.Context, timeout time.Duration, id, state string) error {
	if !rePodID.MatchString(id) {
		return errf("インスタンスの ID が正しくありません: %s", id)
	}
	action := ""
	switch state {
	case "stopped":
		action = "stop"
	case "running":
		action = "start"
	default:
		return errf("想定していない状態です: %s", state)
	}
	st, data, _, err := r.call(ctx, timeout, http.MethodPost, "/v2/pods/"+id+"/action", nil, map[string]string{"action": action})
	// 断られた理由は状態コードで分かるので、本文を読み切れなかったとき(err != nil)でも先に見分ける。
	if action == "start" && st == http.StatusBadRequest {
		return &startRefusal{reply: rpSummary(st, data)}
	}
	if action == "start" && st == http.StatusPaymentRequired {
		return fmt.Errorf("%w: %s", errNoFunds, rpSummary(st, data))
	}
	if err != nil {
		return err
	}
	if st >= 200 && st < 300 {
		return nil
	}
	return errors.New(rpSummary(st, data))
}

// Destroy は破棄を要求する。
func (r *RunPod) Destroy(ctx context.Context, timeout time.Duration, id string) error {
	if !rePodID.MatchString(id) {
		return errf("インスタンスの ID が正しくありません: %s", id)
	}
	st, data, _, err := r.call(ctx, timeout, http.MethodDelete, "/v2/pods/"+id, nil, nil)
	if err != nil {
		return err
	}
	if st >= 200 && st < 300 {
		return nil
	}
	return errors.New(rpSummary(st, data))
}

// SearchOffers は、選んでいる GPU の種類のうち、Secure Cloud に空きがあって料金が上限以内のものを返す。
// RunPod では貸し出し元のマシンを選べないので、候補は GPU の種類ごとに1件になる。
func (r *RunPod) SearchOffers(ctx context.Context, timeout time.Duration) ([]Offer, error) {
	c := r.cfg
	r.setNoOffers("")
	r.setSoldOut(false)
	st, data, _, err := r.call(ctx, timeout, http.MethodGet, "/v2/catalog/gpus", url.Values{"include": {"AVAILABILITY"}, "product": {"POD"}}, nil)
	if err != nil {
		return nil, err
	}
	if st != http.StatusOK {
		return nil, errf("検索に失敗しました (HTTP %d)", st)
	}
	var res struct {
		GPUs *[]struct {
			ID           string `json:"id"`
			Name         string `json:"name"`
			Availability string `json:"availability"`
			Secure       bool   `json:"secure"`
			Price        struct {
				Secure float64 `json:"secure"`
			} `json:"price"`
		} `json:"gpus"`
	}
	if err := json.Unmarshal(data, &res); err != nil {
		return nil, errf("検索の応答を読めません: %w", err)
	}
	if res.GPUs == nil {
		return nil, errors.New(tr("検索の応答が想定と違います"))
	}
	var max float64
	if _, err := fmt.Sscanf(c.MaxPrice, "%g", &max); err != nil {
		return nil, errf("料金の上限を読めません: %s", c.MaxPrice)
	}
	var offers []Offer
	var why []string
	full := false // 空きが無いだけで候補にならなかったものがある
	for _, g := range *res.GPUs {
		name := rpGPUName(g.ID)
		if !c.matchesGPUName(name) && !c.matchesGPUName(g.Name) {
			continue
		}
		switch {
		case !rePodGPU.MatchString(g.ID):
			// 想定していない形の ID は、借りる要求に入れない
		case !g.Secure || g.Price.Secure <= 0:
			why = append(why, trf("%s は RunPod の Secure Cloud では提供されていません", name))
		case strings.EqualFold(g.Availability, "NONE"):
			why = append(why, trf("%s は、いま RunPod の Secure Cloud に空きがありません", name))
			full = full || g.Price.Secure <= max+1e-9
		case g.Price.Secure > max+1e-9:
			why = append(why, trf("%s の料金 $%.2f/時 が、上限 $%s/時 を超えています", name, g.Price.Secure, c.MaxPrice))
		default:
			offers = append(offers, Offer{ID: g.ID, GPUName: name, DphTotal: g.Price.Secure, Geolocation: "Secure Cloud", StorageCost: rpStoppedVolumePrice})
		}
	}
	sort.SliceStable(offers, func(i, j int) bool { return offers[i].DphTotal < offers[j].DphTotal })
	if len(offers) == 0 {
		r.setNoOffers(strings.Join(why, tr("。")))
		r.setSoldOut(full)
	}
	return offers, nil
}

// rePodGPU は GPU の種類の ID の形(例: "NVIDIA GeForce RTX 4090")。
var rePodGPU = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._-]{0,99}$`)

func (r *RunPod) setNoOffers(s string) {
	r.mu.Lock()
	r.noOffers = s
	r.mu.Unlock()
}

func (r *RunPod) whyNoOffers() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.noOffers
}

func (r *RunPod) setSoldOut(v bool) {
	r.mu.Lock()
	r.noStock = v
	r.mu.Unlock()
}

func (r *RunPod) soldOut() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.noStock
}

// Create は GPU の種類 offerID の Pod を借りる要求を出す。raw は応答(記録用)。
//   - SSH の公開鍵は、環境変数 PUBLIC_KEY で渡す(イメージの /start.sh がログイン用の鍵として登録する)。
//   - boot は、コンテナが起動するたびに最初に実行させるスクリプト。終わったらイメージ本来の /start.sh に進む。
//
// はっきり断られたと言えるのは、応答が JSON として読めて HTTP 4xx のときだけ。
// 通信の失敗・5xx・読めない応答は「分からない」(借りられているかもしれない)とする。
func (r *RunPod) Create(ctx context.Context, timeout time.Duration, offerID, boot string) (verdict, id, raw string) {
	verdict, id, _, raw = r.create(ctx, timeout, offerID, boot, nil)
	return verdict, id, raw
}

// reDataCenter はデータセンターの ID の形(例: "EUR-IS-1")。
var reDataCenter = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,31}$`)

// CreateElsewhere は Create と同じ要求を、avoid のデータセンターを除いて出す。where は借りられた場所。
// 場所を指定した要求は、そのどこにも空きが無ければ断られる(ほかの場所に回されない。2026 年 12 月の実測)。
// ctx が取り消されたら、借りる要求を出す前ならそこで止める(createRefused)。出した後は、取り消されても結果を待つ。
func (r *RunPod) CreateElsewhere(ctx context.Context, timeout time.Duration, offerID, boot string, avoid []string) (verdict, id, where, raw string) {
	all, err := r.dataCenters(ctx, timeout)
	if err != nil {
		return createRefused, "", "", err.Error() // 要求は出していない
	}
	if err := ctx.Err(); err != nil {
		return createRefused, "", "", err.Error() // 要求は出していない
	}
	skip := map[string]bool{}
	for _, a := range avoid {
		skip[a] = true
	}
	var dcs []string
	for _, d := range all {
		if !skip[d] {
			dcs = append(dcs, d)
		}
	}
	if len(dcs) == 0 {
		return createRefused, "", "", tr("ほかに借りられる場所がありません")
	}
	return r.create(context.WithoutCancel(ctx), timeout, offerID, boot, dcs)
}

// dataCenters はデータセンターの ID の一覧を返す。
func (r *RunPod) dataCenters(ctx context.Context, timeout time.Duration) ([]string, error) {
	st, data, _, err := r.call(ctx, timeout, http.MethodGet, "/v2/catalog/datacenters", nil, nil)
	if err != nil {
		return nil, err
	}
	if st != http.StatusOK {
		return nil, errf("場所の一覧の取得に失敗しました (HTTP %d)", st)
	}
	var res struct {
		DataCenters *[]struct {
			ID string `json:"id"`
		} `json:"dataCenters"`
	}
	if err := json.Unmarshal(data, &res); err != nil || res.DataCenters == nil {
		return nil, errors.New(tr("場所の一覧の応答が想定と違います"))
	}
	var ids []string
	for _, d := range *res.DataCenters {
		if reDataCenter.MatchString(d.ID) { // 想定していない形の ID は、借りる要求に入れない
			ids = append(ids, d.ID)
		}
	}
	sort.Strings(ids)
	return ids, nil
}

// create は借りる要求を出す。dcs が空でなければ、借りる場所をそのデータセンターに限る。
func (r *RunPod) create(ctx context.Context, timeout time.Duration, offerID, boot string, dcs []string) (verdict, id, where, raw string) {
	c := r.cfg
	r.setSoldOut(false)
	if !rePodGPU.MatchString(offerID) {
		return createRefused, "", "", trf("GPU の種類の ID が正しくありません: %s", offerID)
	}
	pub, err := readPublicKey(c.KeyFile + ".pub")
	if err != nil {
		return createRefused, "", "", err.Error() // 要求は出していない
	}
	body := map[string]any{
		"name":   c.Label,
		"image":  c.Image,
		"gpu":    map[string]any{"id": offerID, "count": 1},
		"cloud":  "SECURE",
		"disk":   rpContainerDiskGB,
		"mounts": map[string]any{"persistent": map[string]any{"size": c.DiskGB, "path": rpVolumePath}},
		"ports":  []string{"22/tcp"},
		"env":    map[string]string{"PUBLIC_KEY": pub + " katago-gaas"},
		"cmd":    []string{"bash", "-c", boot + "\nexec /start.sh\n"},
	}
	if len(dcs) > 0 {
		body["dataCenterIds"] = dcs
	}
	st, data, _, err := r.call(ctx, timeout, http.MethodPost, "/v2/pods", nil, body)
	raw = rpSummary(st, data)
	if err != nil {
		return createUnknown, "", "", raw + " error: " + err.Error()
	}
	var res struct {
		ID           string `json:"id"`
		DataCenterID string `json:"dataCenterId"`
	}
	parsed := json.Unmarshal(data, &res) == nil && strings.HasPrefix(strings.TrimSpace(string(data)), "{")
	switch {
	case parsed && st >= 200 && st < 300 && rePodID.MatchString(res.ID):
		return createOK, res.ID, res.DataCenterID, raw
	case parsed && st >= 400 && st < 500:
		// 空きが無いときは HTTP 400 で断られる(API キーや要求の中身の問題は、別の状態コードになる)。
		r.setSoldOut(st == http.StatusBadRequest)
		return createRefused, "", "", raw
	}
	return createUnknown, "", "", raw
}

// Credit は残高(ドル)を返す。
func (r *RunPod) Credit(ctx context.Context, timeout time.Duration) (float64, error) {
	st, data, _, err := r.call(ctx, timeout, http.MethodGet, "/v2/billing/balance", nil, nil)
	if err != nil {
		return 0, err
	}
	return rpBalance(st, data)
}

func rpBalance(st int, data []byte) (float64, error) {
	if err := rpKeyError(st); err != nil {
		return 0, err
	}
	var res struct {
		Balance *float64 `json:"balanceAmount"`
	}
	if err := json.Unmarshal(data, &res); err != nil || res.Balance == nil {
		return 0, errors.New(tr("残高の応答を読めません"))
	}
	return *res.Balance, nil
}

// rpKeyError は、応答の状態コードから API キーの問題を見分ける。問題が無ければ nil。
func rpKeyError(st int) error {
	switch {
	case st == http.StatusUnauthorized:
		return errBadKey
	case st == http.StatusForbidden:
		return errKeyScope
	case st < 200 || st >= 300:
		return fmt.Errorf("HTTP %d", st)
	}
	return nil
}

// CheckKey は、いまの API キーで、このプログラムが使う操作(Pod の一覧・GPU の一覧・残高)を呼べるかを確かめる。
// キーが受け付けられなければ errBadKey、権限が足りなければ errKeyScope。
func (r *RunPod) CheckKey(ctx context.Context, timeout time.Duration) (credit float64, err error) {
	for _, c := range []struct {
		path string
		q    url.Values
	}{
		{"/v2/pods", url.Values{"limit": {"1"}}},
		{"/v2/catalog/gpus", url.Values{"product": {"POD"}}},
	} {
		st, _, _, err := r.call(ctx, timeout, http.MethodGet, c.path, c.q, nil)
		if err != nil {
			return 0, err
		}
		if err := rpKeyError(st); err != nil {
			return 0, err
		}
	}
	return r.Credit(ctx, timeout)
}
