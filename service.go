package main

import (
	"context"
	"errors"
	"strings"
	"time"
)

// service は、対応している GPU の貸し出しサービス1つ分の、変わらない情報。
type service struct {
	ID   string // 設定ファイル(SERVICE=)での名前
	Name string // 表示名

	ConsoleURL string // インスタンスの管理画面
	KeyPageURL string // API キーを作るページ
	BillingURL string // チャージするページ
	KeyHelp    string // API キーの作り方の説明(入力欄に表示する)

	APIBase    string // API の接続先の既定値
	APIBaseKey string // 接続先を差し替える設定の名前
	APIHost    string // API キーを送ってよい接続先のドメイン

	KeyEnv     string   // API キーを渡す環境変数
	KeyFileEnv string   // API キーのファイルを指す環境変数
	KeyStore   string   // 初期設定で入力された API キーの保存先(StateDir の中)
	KeyFile    []string // ほかの道具と共用の API キーのファイル(ホームからの相対パス)

	Image     string            // コンテナイメージの既定値
	MinDiskGB int               // 借りるディスクの最小の容量(GB)
	MaxPrices map[string]string // GPU の種類ごとの、1時間あたりの料金の上限(ドル)の既定値
	Suffix    string            // サービスごとに分ける記録のファイル名に付ける語

	StorageCap   bool // ディスク料金の上限(MAX_STORAGE_PRICE)で候補を絞れる
	RegisterKey  bool // SSH の公開鍵を、前もってアカウントに登録しておく必要がある
	AddrChanges  bool // 再開のたびに SSH の接続先(ポート)が変わる
	ShowRefusal  bool // 借りる要求や再開の要求が断られたとき、応答に入っている理由を表示する
	HostKeyAlias bool // SSH のホスト鍵を、接続先ではなくインスタンスの ID で覚える
	BootPrep     bool // 新しく借りたインスタンスが、起動時に自分で KataGo の準備と試運転を始める
	PackBoot     bool // 起動時のスクリプトの長さに上限があるので、短くまとめて渡す
	Spares       bool // 停止中のインスタンスを複数持てる(起動を断られたことがすぐ分かるので、別のインスタンスをすぐ試せる)
	StartQueues  bool // 断られた起動の要求が順番待ちとして残り、GPU が空くとひとりでに起動する(断られたインスタンスは残さずに破棄する)

	// 新しく借りたインスタンスの起動がこの秒数を超えたら、別の場所で借り直す(0 = しない)。既定値。
	// 同じ GPU を別の場所で借りられるサービス(relocator)でだけ使う。
	SlowBootSec int

	// 空きが無くて借りられなかったときに、少し待って探し直す回数(0 = しない)。
	// 空きが短い間隔で切れたり戻ったりするサービス(restocker)でだけ使う。
	RentRetries int

	ResumeHint  string // 再開にかかる時間の目安
	BootHint    string // 新しく借りたときの起動にかかる時間の目安
	NoOfferHint string // 候補が見つからなかったときの案内
}

// vast.ai の minDiskGB: 4 GB で頼んだところ、8 GB が割り当てられて 8 GB 分が課金された(2026 年 12 月の実測)。
// 見積もりと表示を実際の課金に合わせるため、これより小さい指定は切り上げる。
// 料金の上限は 2026 年 12 月の相場(最安〜中央値)に少し余裕を足した値。
var svcVast = &service{
	ID:         "vastai",
	Name:       "vast.ai",
	ConsoleURL: "https://console.vast.ai/instances/",
	KeyPageURL: "https://cloud.vast.ai/manage-keys/",
	BillingURL: "https://cloud.vast.ai/billing/",
	KeyHelp:    "API キーは vast.ai の「Keys」ページで作れます(下のボタンで開きます)。",
	APIBase:    "https://console.vast.ai/api",
	APIBaseKey: "VAST_API_BASE",
	APIHost:    "vast.ai",
	KeyEnv:     "VAST_API_KEY",
	KeyFileEnv: "VAST_API_KEY_FILE",
	KeyStore:   "api_key.dat",
	KeyFile:    []string{".config", "vastai", "vast_api_key"},
	Image:      "nvidia/cuda:12.8.1-cudnn-runtime-ubuntu22.04",
	MinDiskGB:  8,
	MaxPrices:  map[string]string{"RTX 3090": "0.30", "RTX 4090": "0.60", "RTX 5090": "0.90"},

	StorageCap:  true,
	RegisterKey: true,
	BootPrep:    true,
	PackBoot:    true,
	Spares:      true,
	StartQueues: true,

	ResumeHint:  "30 秒〜1分ほど",
	BootHint:    "1〜7分",
	NoOfferHint: "MAX_PRICE か MAX_STORAGE_PRICE を上げて試してください",
}

// RunPod は Secure Cloud だけを使う。料金は GPU の種類ごとに決まっている(2026 年 12 月: RTX 3090 $0.50、
// RTX 4090 $0.89、RTX 5090 $1.39)。上限はそれに少し余裕を足した値。
// ディスクは、停止しても残るボリューム(/workspace)の容量。10 GB が最小。
var svcRunPod = &service{
	ID:         "runpod",
	Name:       "RunPod",
	ConsoleURL: "https://console.runpod.io/pods",
	KeyPageURL: "https://console.runpod.io/user/settings",
	BillingURL: "https://console.runpod.io/user/billing",
	KeyHelp: "API キーは RunPod の「Settings」の「API Keys」で作れます(下のボタンで開きます)。\r\n" +
		"権限を絞る場合は、Pods を Read/Write、Catalog と Billing を Read にしてください。",
	APIBase:    "https://api.runpod.io",
	APIBaseKey: "RUNPOD_API_BASE",
	APIHost:    "runpod.io",
	KeyEnv:     "RUNPOD_API_KEY",
	KeyFileEnv: "RUNPOD_API_KEY_FILE",
	KeyStore:   "api_key_runpod.dat",
	KeyFile:    []string{".config", "runpod", "api_key"},
	Image:      "runpod/pytorch:2.8.0-py3.11-cuda12.8.1-cudnn-devel-ubuntu22.04",
	MinDiskGB:  10,
	MaxPrices:  map[string]string{"RTX 3090": "0.60", "RTX 4090": "1.00", "RTX 5090": "1.60"},
	Suffix:     "_runpod",

	AddrChanges:  true,
	HostKeyAlias: true,
	ShowRefusal:  true,
	BootPrep:     true,
	Spares:       true,

	// ふだんは数秒で起動するが、まれに 2 分以上掛かるマシンに当たる(2026 年 12 月の実測: 2〜7 秒が 10 回、140 秒が 1 回)。
	// 見切りは、ふだんの最長(7 秒)の 2 倍ほどにしてある。
	SlowBootSec: 15,

	// 空きの案内は数秒で「無い」と「ある」が入れ替わることがあり、空きがあると案内された直後の
	// 借りる要求が「空きが無い」と断られることもある(2026 年 12 月の実測: 案内は 6 秒で入れ替わり、
	// 断られた 12 秒後に同じ要求が通った)。
	RentRetries: 3,

	ResumeHint:  "10〜20 秒ほど",
	BootHint:    "20 秒〜1分ほど",
	NoOfferHint: "時間をおいて試すか、別の GPU を選んでください(料金が上限を超えているときは MAX_PRICE を上げてください)",
}

var services = []*service{svcVast, svcRunPod}

// findService は設定ファイルでの名前からサービスを探す(大文字小文字と "." の有無は問わない)。
func findService(name string) (*service, bool) {
	n := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(name), ".", ""))
	if n == "vast" {
		n = "vastai"
	}
	for _, s := range services {
		if s.ID == n {
			return s, true
		}
	}
	return nil, false
}

func serviceIDs(sep string) string {
	var ids []string
	for _, s := range services {
		ids = append(ids, s.ID)
	}
	return strings.Join(ids, sep)
}

// Provider は、サービスの API のうち、このプログラムが使う操作。
type Provider interface {
	// SetKey は、以後の呼び出しに使う API キーを差し替える(初期設定で使う)。
	SetKey(key string)
	// ListInstances は自分のインスタンスをすべて返す。
	ListInstances(ctx context.Context, timeout time.Duration) ([]Instance, error)
	// ShowInstance は1台の状態を返す。存在しなければ (nil, nil)。
	ShowInstance(ctx context.Context, timeout time.Duration, id string) (*Instance, error)
	// SetState は停止("stopped")または起動("running")を要求する。要求が受け付けられたら nil。
	// 起動をはっきり断られたとき(GPU が他の利用者に使われているとき)は errStartRefused、
	// 残高が足りなくて断られたときは errNoFunds を含むエラーを返す。
	SetState(ctx context.Context, timeout time.Duration, id, state string) error
	// Destroy は破棄を要求する。
	Destroy(ctx context.Context, timeout time.Duration, id string) error
	// SearchOffers は条件に合う貸し出し候補を返す。
	SearchOffers(ctx context.Context, timeout time.Duration) ([]Offer, error)
	// Create は候補 offerID を借りる要求を出す。boot は起動のたびに実行させるスクリプト。raw は応答(記録用)。
	Create(ctx context.Context, timeout time.Duration, offerID, boot string) (verdict, id, raw string)
	// Credit は残高(ドル)を返す。
	Credit(ctx context.Context, timeout time.Duration) (float64, error)
	// CheckKey は、いまの API キーが使えるかを確かめて残高を返す(初期設定で使う)。
	// キーが受け付けられなければ errBadKey、権限が足りなければ errKeyScope、通信の失敗などはそれ以外のエラー。
	CheckKey(ctx context.Context, timeout time.Duration) (credit float64, err error)
}

// keyRegistrar は、SSH の公開鍵をアカウントに登録しておくサービスの操作。
type keyRegistrar interface {
	ListSSHKeys(ctx context.Context, timeout time.Duration) ([]SSHKey, error)
	AddSSHKey(ctx context.Context, timeout time.Duration, publicKey string) error
}

// relocator は、同じ GPU を別の場所(データセンター)で借りられるサービス。
// 新しく借りたインスタンスの起動が遅いときに、別の場所で借り直すのに使う。
type relocator interface {
	// CreateElsewhere は Create と同じ要求を、avoid の場所を除いて出す。where は借りられた場所(分からなければ空)。
	// avoid 以外に借りられる場所が無ければ、verdict は createRefused。
	// ctx が取り消されたら、借りる要求を出す前ならそこで止める(createRefused)。出した後は結果を待つ。
	CreateElsewhere(ctx context.Context, timeout time.Duration, offerID, boot string, avoid []string) (verdict, id, where, raw string)
}

// offerExplainer は、候補が見つからなかった理由を説明できるサービスの操作。
type offerExplainer interface {
	// whyNoOffers は、直前の SearchOffers で候補が無かった理由(無ければ空)。
	whyNoOffers() string
}

// restocker は、空きが短い間隔で切れたり戻ったりするサービスが実装する。
type restocker interface {
	// soldOut は、直前の SearchOffers か Create が「いまは空きが無い」という理由で終わったかどうか
	// (少し待てば借りられることがある)。
	soldOut() bool
}

var (
	// errBadKey は「API キーが受け付けられなかった」ことを表す。
	errBadKey error = msgErr("API キーが受け付けられませんでした")
	// errKeyScope は「API キーは有効だが、必要な権限が付いていない」ことを表す。
	errKeyScope error = msgErr("API キーに必要な権限がありません")
	// errStartRefused は「起動の要求がはっきり断られた」ことを表す(GPU が他の利用者に使われているなど)。
	errStartRefused error = msgErr("起動の要求が断られました")
	// errNoFunds は「残高が足りないので断られた」ことを表す。
	errNoFunds error = msgErr("残高が足りません")
)

// startRefusal は、起動の要求を断られたときのエラー(errors.Is で errStartRefused に一致する)。
// reply は、断ってきた応答の要約。
type startRefusal struct{ reply string }

func (e *startRefusal) Error() string { return errStartRefused.Error() + ": " + e.reply }
func (e *startRefusal) Unwrap() error { return errStartRefused }

// refusalReply は、err が起動を断られたことを表すときに、断ってきた応答の要約を返す(それ以外は "")。
func refusalReply(err error) string {
	var r *startRefusal
	if errors.As(err, &r) {
		return r.reply
	}
	return ""
}

// newProvider は、選んでいるサービスの API の呼び出しを作る。
func newProvider(cfg *Config) Provider {
	if cfg.svc() == svcRunPod {
		return newRunPod(cfg)
	}
	return newAPI(cfg)
}
