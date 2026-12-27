package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// 初期設定: 使うサービスの API キー、SSH の鍵、LizzieYzy のエンジン登録を整える。
// 画面とのやり取りは setupUI を通す(テストでは差し替える)。

const (
	engineName = "KataGo (katago-gaas)"
	// legacyEngineName は、対応するサービスが vast.ai だけだったころの登録名。登録し直すときに engineName に直す。
	legacyEngineName = "KataGo (vast.ai)"
	lizzieReleaseURL = "https://github.com/yzyray/lizzieyzy/releases"
)

// setupUI は初期設定の途中で利用者に尋ねる窓口。
type setupUI interface {
	// AskAPIKey は API キーの入力を求める。取り消されたら ok=false。
	AskAPIKey(message string) (key string, ok bool)
	// Confirm は はい/いいえ を尋ねる。
	Confirm(message string) bool
	// PickFolder はフォルダを選んでもらう。取り消されたら ok=false。
	PickFolder(message string) (dir string, ok bool)
	// Info は知らせを表示して、読んだことを確かめる。
	Info(message string)
}

// --- SSH の鍵 ---

func sshKeygenPath(cfg *Config) string {
	name := "ssh-keygen"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if filepath.IsAbs(cfg.SSHExe) {
		return filepath.Join(filepath.Dir(cfg.SSHExe), name)
	}
	return name
}

func (a *App) sshKeygen(ctx context.Context, stdout *bytes.Buffer, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, a.cfg.op(60*time.Second))
	defer cancel()
	cmd := exec.CommandContext(ctx, sshKeygenPath(a.cfg), args...)
	cmd.Stdin = nil // パスフレーズを尋ねられても待ち続けない
	if stdout != nil {
		cmd.Stdout = stdout
	}
	cmd.WaitDelay = 3 * time.Second
	hideWindow(cmd)
	return cmd.Run()
}

// ensureSSHKey は SSH の鍵(秘密鍵と公開鍵)が手元にあるようにする。無ければ作る。
// created は、この呼び出しで新しく作ったかどうか。
func (a *App) ensureSSHKey(ctx context.Context) (created bool, err error) {
	key := a.cfg.KeyFile
	pub := key + ".pub"
	if _, err := os.Stat(key); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(key), 0o700); err != nil {
			return false, fmt.Errorf("フォルダを作れません: %s", filepath.Dir(key))
		}
		// 秘密鍵が無いのに公開鍵だけ残っている場合、その公開鍵はここでは使えない。
		// ほかで使っている鍵かもしれないので、消さずに名前を変えて残す。
		if _, err := os.Stat(pub); err == nil {
			kept := fmt.Sprintf("%s.%s.bak", pub, time.Now().Format("20060102-150405"))
			if err := os.Rename(pub, kept); err != nil {
				return false, fmt.Errorf("残っている公開鍵を退避できません: %s", pub)
			}
			a.say("秘密鍵の無い公開鍵が残っていたので、名前を変えて残しました: %s", kept)
		} else if !errors.Is(err, os.ErrNotExist) {
			return false, fmt.Errorf("SSH の公開鍵を確かめられません: %s", pub)
		}
		if err := a.sshKeygen(ctx, nil, "-q", "-t", "ed25519", "-N", "", "-C", "katago-gaas", "-f", key); err != nil {
			return false, fmt.Errorf("SSH の鍵を作れませんでした(%s): %v", sshKeygenPath(a.cfg), err)
		}
		created = true
	} else if err != nil {
		return false, fmt.Errorf("SSH の秘密鍵を確かめられません: %s", key)
	}
	if _, err := os.Stat(pub); errors.Is(err, os.ErrNotExist) {
		// 公開鍵のファイルだけ無い → 秘密鍵から作り直す
		var out bytes.Buffer
		if err := a.sshKeygen(ctx, &out, "-y", "-f", key); err != nil {
			return created, fmt.Errorf("SSH の公開鍵を作れませんでした(鍵にパスフレーズが付いていると使えません): %s", key)
		}
		if err := os.WriteFile(pub, out.Bytes(), 0o644); err != nil {
			return created, fmt.Errorf("SSH の公開鍵を保存できません: %s", pub)
		}
	}
	if _, err := readPublicKey(pub); err != nil {
		return created, err
	}
	return created, nil
}

// normalizeKey は公開鍵の1行から「種類 本体」だけを取り出す(末尾の覚え書きは比べない)。
func normalizeKey(line string) string {
	f := strings.Fields(line)
	if len(f) < 2 || !strings.HasPrefix(f[0], "ssh-") && !strings.HasPrefix(f[0], "ecdsa-") && !strings.HasPrefix(f[0], "sk-") {
		return ""
	}
	return f[0] + " " + f[1]
}

func readPublicKey(pubPath string) (string, error) {
	b, err := os.ReadFile(pubPath)
	if err != nil {
		return "", fmt.Errorf("SSH の公開鍵を読めません: %s", pubPath)
	}
	k := normalizeKey(strings.TrimPrefix(string(b), "\ufeff"))
	if k == "" {
		return "", fmt.Errorf("SSH の公開鍵の中身が正しくありません: %s", pubPath)
	}
	return k, nil
}

func keyStamp(normalized string) string {
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:16])
}

func (c *Config) keyRegisteredPath() string {
	return filepath.Join(c.StateDir, "ssh_key_registered.txt")
}

// keyRegisteredLocally は、いまの公開鍵をサービスのアカウントに登録済みと記録してあるかどうか
// (公開鍵をアカウントに登録しておくサービス = vast.ai で使う)。
func (a *App) keyRegisteredLocally() bool {
	k, err := readPublicKey(a.cfg.KeyFile + ".pub")
	if err != nil {
		return false
	}
	b, err := os.ReadFile(a.cfg.keyRegisteredPath())
	return err == nil && strings.TrimSpace(string(b)) == a.registeredStamp(k)
}

// registeredStamp は「この公開鍵を、いまの API キーのアカウントに登録した」ことの記録に使う値。
// API キーを別のアカウントのものに替えたら、登録を確かめ直すことになる。
func (a *App) registeredStamp(normalizedKey string) string {
	return keyStamp(normalizedKey + "|" + keyStamp(a.cfg.APIKey))
}

// ensureKeyRegistered は公開鍵がサービスのアカウントに登録されているようにする。
// added は、この呼び出しで新しく登録したかどうか。
func (a *App) ensureKeyRegistered(ctx context.Context) (added bool, err error) {
	name := a.cfg.svc().Name
	reg, ok := a.api.(keyRegistrar)
	if !ok {
		return false, fmt.Errorf("%s では SSH 鍵の登録を扱えません", name)
	}
	k, err := readPublicKey(a.cfg.KeyFile + ".pub")
	if err != nil {
		return false, err
	}
	has := func() (bool, error) {
		keys, err := reg.ListSSHKeys(ctx, 60*time.Second)
		if err != nil {
			return false, err
		}
		for _, x := range keys {
			if normalizeKey(x.PublicKey) == k {
				return true, nil
			}
		}
		return false, nil
	}
	ok, err = has()
	if err != nil {
		return false, fmt.Errorf("%s に登録された SSH 鍵の一覧を取得できませんでした: %v", name, err)
	}
	if !ok {
		if err := reg.AddSSHKey(ctx, 60*time.Second, k+" katago-gaas"); err != nil {
			return false, fmt.Errorf("SSH 鍵を %s に登録できませんでした: %v", name, err)
		}
		// 登録されたことを一覧で確かめる
		if ok, err = has(); err != nil || !ok {
			return false, fmt.Errorf("SSH 鍵を %s に登録しましたが、一覧で確かめられませんでした", name)
		}
		added = true
	}
	if err := os.MkdirAll(a.cfg.StateDir, 0o700); err == nil {
		_ = writeFileAtomic(a.cfg.keyRegisteredPath(), []byte(a.registeredStamp(k)+"\n"), 0o600)
	}
	return added, nil
}

// --- LizzieYzy ---

// findLizzieJar は LizzieYzy の本体(jar)を dir の中から探す。無ければ空。
func findLizzieJar(dir string) string {
	if dir == "" {
		return ""
	}
	m, _ := filepath.Glob(filepath.Join(dir, "lizzie-yzy*.jar"))
	if len(m) == 0 {
		return ""
	}
	sort.Strings(m)
	for i := len(m) - 1; i >= 0; i-- {
		if strings.Contains(filepath.Base(m[i]), "shaded") {
			return m[i]
		}
	}
	return m[len(m)-1]
}

// lizzieProgram は LizzieYzy を起動するプログラム(Java)と引数を返す。
// フォルダに同梱の Java があればそれを使い、無ければ PATH の Java を使う。
func lizzieProgram(dir string) (exe string, args []string, err error) {
	jar := findLizzieJar(dir)
	if jar == "" {
		return "", nil, fmt.Errorf("LizzieYzy が見つかりません(lizzie-yzy*.jar がありません): %s", dir)
	}
	java := "javaw"
	if runtime.GOOS == "windows" {
		java = "javaw.exe"
	}
	if m, _ := filepath.Glob(filepath.Join(dir, "jre", "*", "bin", java)); len(m) > 0 {
		sort.Strings(m)
		exe = m[len(m)-1]
	} else if p, e := exec.LookPath(java); e == nil {
		exe = p
	} else {
		return "", nil, fmt.Errorf("LizzieYzy を起動するプログラム(Java)が見つかりません。Java 同梱の LizzieYzy(windows64.with.java)を使ってください: %s", dir)
	}
	return exe, []string{"-jar", filepath.Base(jar)}, nil
}

// findLizzieDirs は LizzieYzy のフォルダの候補を、よく置かれる場所から探す。
func findLizzieDirs(home string) []string {
	var roots []string
	for _, r := range []string{"LizzieYzy", "lizzieyzy", "Desktop", "Downloads", "Documents",
		filepath.Join("OneDrive", "Desktop"), filepath.Join("OneDrive", "Documents")} {
		roots = append(roots, filepath.Join(home, r))
	}
	seen := map[string]bool{}
	var out []string
	for _, root := range roots {
		for _, pat := range []string{"lizzie-yzy*.jar", filepath.Join("*", "lizzie-yzy*.jar"), filepath.Join("*", "*", "lizzie-yzy*.jar")} {
			m, _ := filepath.Glob(filepath.Join(root, pat))
			sort.Strings(m)
			for _, jar := range m {
				d := filepath.Dir(jar)
				if key := strings.ToLower(d); !seen[key] {
					seen[key] = true
					out = append(out, d)
				}
			}
		}
	}
	return out
}

// quoteArg は、空白などを含む語を LizzieYzy のエンジンコマンド用に二重引用符で囲む。
func quoteArg(s string) string {
	if strings.ContainsAny(s, " \t'") {
		return `"` + s + `"`
	}
	return s
}

// engineCommand は LizzieYzy に登録するエンジンコマンド。
func engineCommand(cfg *Config) string {
	return quoteArg(cfg.SSHExe) + " -F " + quoteArg(cfg.SSHConf) + " katago-gaas /root/katago/gtp.sh"
}

// isOurEngine は、エンジンコマンドがこの仕組みのものかどうか。
// 設定ファイル名・接続先名・起動するスクリプトの3つがそろっているものだけを対象にする
// (利用者が別に作ったエンジンを書き換えないように)。
func isOurEngine(command string) bool {
	return strings.Contains(command, "katago_gaas.conf") &&
		strings.Contains(command, " katago-gaas ") &&
		strings.HasSuffix(strings.TrimSpace(command), "/root/katago/gtp.sh")
}

// lizzieEngine は LizzieYzy の設定(config.txt)の、エンジン登録の状態。
type lizzieEngine struct {
	Registered bool // この仕組みのエンジンが、いまのコマンドで登録されている
	Others     int  // ほかのエンジンの数
}

func readLizzieConfig(dir string) (root map[string]any, exists bool, err error) {
	path := filepath.Join(dir, "config.txt")
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]any{}, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("LizzieYzy の設定を読めません: %s", path)
	}
	b = bytes.TrimPrefix(b, []byte("\ufeff"))
	if !utf8.Valid(b) {
		return nil, true, fmt.Errorf("LizzieYzy の設定を読めません(文字の形式が想定と違います): %s", path)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber() // 数値の書き方を変えない
	if err := dec.Decode(&root); err != nil || root == nil {
		return nil, true, fmt.Errorf("LizzieYzy の設定を読めません(形式が想定と違います): %s", path)
	}
	// 後ろに余分な内容があるファイルは、書き換えるとその部分を失うので扱わない。
	if _, err := dec.Token(); err != io.EOF {
		return nil, true, fmt.Errorf("LizzieYzy の設定を読めません(形式が想定と違います): %s", path)
	}
	return root, true, nil
}

// engineList は設定の中のエンジン一覧を取り出す。create のときは無ければ作る。
// 想定と違う形(一覧が配列でないなど)ならエラー。
func engineList(root map[string]any, create bool) (leelaz map[string]any, list []any, err error) {
	bad := errors.New("LizzieYzy の設定の形式が想定と違います")
	switch v := root["leelaz"].(type) {
	case map[string]any:
		leelaz = v
	case nil:
		if !create {
			return nil, nil, nil
		}
		leelaz = map[string]any{}
		root["leelaz"] = leelaz
	default:
		return nil, nil, bad
	}
	switch v := leelaz["engine-settings-list"].(type) {
	case []any:
		list = v
	case nil:
	default:
		return nil, nil, bad
	}
	return leelaz, list, nil
}

// lizzieEngineState は LizzieYzy のエンジン登録の状態を調べる(何も変更しない)。
func lizzieEngineState(dir, command string) (lizzieEngine, error) {
	var st lizzieEngine
	root, _, err := readLizzieConfig(dir)
	if err != nil {
		return st, err
	}
	_, list, err := engineList(root, false)
	if err != nil {
		return st, err
	}
	for _, e := range list {
		m, _ := e.(map[string]any)
		c, _ := m["command"].(string)
		switch {
		case c == command:
			st.Registered = true
		case isOurEngine(c):
		default:
			st.Others++
		}
	}
	return st, nil
}

// registerLizzieEngine は LizzieYzy の設定にエンジン「KataGo (katago-gaas)」を登録する。
// すでにこの仕組みのエンジンがあれば、コマンドだけをいまのものに直す(以前の登録名のままなら、名前も直す)。
// makeDefault のときは既定のエンジンにする(ほかのエンジンが無いときは常に既定にする)。
// 変更する前に、元の設定を config.txt.katago-gaas.bak に1度だけ控える。
func registerLizzieEngine(dir, command string, makeDefault bool) error {
	root, exists, err := readLizzieConfig(dir)
	if err != nil {
		return err
	}
	leelaz, list, err := engineList(root, true)
	if err != nil {
		return err
	}
	found, others := false, 0
	for _, e := range list {
		m, _ := e.(map[string]any)
		if m == nil {
			continue
		}
		if c, _ := m["command"].(string); isOurEngine(c) {
			m["command"] = command // 重複して登録されていたら、どれもいまのコマンドに直す
			if n, _ := m["name"].(string); n == legacyEngineName {
				m["name"] = engineName
			}
			if found {
				m["isDefault"] = false
				continue
			}
			found = true
			if makeDefault {
				m["isDefault"] = true
			}
		} else {
			others++
		}
	}
	isDefault := makeDefault || others == 0
	if !found {
		list = append(list, map[string]any{
			"name": engineName, "command": command, "preload": false,
			"width": 19, "height": 19, "komi": 6.5, "isDefault": isDefault,
			"useJavaSSH": false, "ip": "", "port": "", "userName": "", "password": "",
			"useKeyGen": false, "keyGenPath": "", "initialCommand": "",
		})
	}
	if isDefault {
		for _, e := range list {
			if m, _ := e.(map[string]any); m != nil {
				if c, _ := m["command"].(string); !isOurEngine(c) {
					m["isDefault"] = false
				}
			}
		}
	}
	leelaz["engine-settings-list"] = list
	return saveLizzieConfig(dir, root, exists)
}

// renameLegacyLizzieEngine は、以前の登録名のまま残っているこの仕組みのエンジンの、名前だけをいまの名前に直す。
// コマンド・既定の指定・並び順は変えない。直すものが無ければ、何も書き込まずに false を返す。
func renameLegacyLizzieEngine(dir string) (bool, error) {
	root, exists, err := readLizzieConfig(dir)
	if err != nil || !exists {
		return false, err
	}
	_, list, err := engineList(root, false)
	if err != nil {
		return false, err
	}
	renamed := false
	for _, e := range list {
		m, _ := e.(map[string]any)
		if m == nil {
			continue
		}
		c, _ := m["command"].(string)
		if n, _ := m["name"].(string); n == legacyEngineName && isOurEngine(c) {
			m["name"] = engineName
			renamed = true
		}
	}
	if !renamed {
		return false, nil
	}
	return true, saveLizzieConfig(dir, root, true)
}

// saveLizzieConfig は LizzieYzy の設定を書き込む。
// すでに設定があるとき(exists)は、書き込む前に、元の設定を config.txt.katago-gaas.bak に1度だけ控える。
func saveLizzieConfig(dir string, root map[string]any, exists bool) error {
	path := filepath.Join(dir, "config.txt")
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(root); err != nil {
		return err
	}
	if exists {
		bak := path + ".katago-gaas.bak"
		if _, err := os.Stat(bak); errors.Is(err, os.ErrNotExist) {
			old, err := os.ReadFile(path)
			if err != nil {
				return fmt.Errorf("LizzieYzy の設定を読めません: %s", path)
			}
			if err := writeFileAtomic(bak, old, 0o644); err != nil {
				return fmt.Errorf("LizzieYzy の設定の控えを作れません: %s", bak)
			}
		} else if err != nil {
			return fmt.Errorf("LizzieYzy の設定の控えを確かめられません: %s", bak)
		}
	}
	if err := writeFileAtomic(path, buf.Bytes(), 0o644); err != nil {
		return fmt.Errorf("LizzieYzy の設定を書き込めません: %s", path)
	}
	return nil
}

// --- 初期設定の全体 ---

// setupNeeds は、解析を始める前に済ませておく必要のある初期設定の項目を返す(通信はしない)。
// 空なら初期設定は済んでいる。
func (a *App) setupNeeds() []string {
	var needs []string
	svc := a.cfg.svc()
	if a.cfg.APIKey == "" {
		needs = append(needs, svc.Name+" の API キー")
	}
	keyOK := svc.RegisterKey && a.keyRegisteredLocally()
	if !svc.RegisterKey {
		// 公開鍵は借りるときに渡すので、手元に鍵があればよい
		_, err := readPublicKey(a.cfg.KeyFile + ".pub")
		keyOK = err == nil
	}
	if !keyOK {
		needs = append(needs, "SSH の鍵")
	} else if _, err := os.Stat(a.cfg.KeyFile); err != nil {
		needs = append(needs, "SSH の鍵")
	}
	if findLizzieJar(a.cfg.LizzieDir) == "" {
		needs = append(needs, "LizzieYzy のフォルダ")
	} else if st, err := lizzieEngineState(a.cfg.LizzieDir, engineCommand(a.cfg)); err != nil || !st.Registered {
		needs = append(needs, "LizzieYzy のエンジン登録")
	}
	return needs
}

// setup は初期設定を順に進める。すべて整ったら true。
// 途中で取り消されたり失敗したりしたら、そこまでの結果は残したまま false を返す。
func (a *App) setup(ctx context.Context, ui setupUI) bool {
	cfg := a.cfg
	if err := os.MkdirAll(cfg.StateDir, 0o700); err != nil {
		a.say("フォルダを作れません: %s", cfg.StateDir)
		return false
	}

	// 1. API キー
	svc := cfg.svc()
	name := svc.Name
	noCredit := name + " の残高がありません。\r\nGPU を借りるには、" + name + " の Billing ページでチャージしてください。\r\n" + svc.BillingURL
	offline := name + " に接続できませんでした。\r\nインターネット接続を確かめて、もう一度「初期設定」を実行してください。"
	a.say("初期設定 1/3: %s の API キーを確かめます", name)
	msg := name + " の API キーを貼り付けてください。\r\n\r\n" +
		svc.KeyHelp + "\r\n" +
		"キーはこの PC の中に、あなたの Windows アカウントでだけ読める形で保存します。"
	for {
		if cfg.APIKey == "" {
			key, ok := ui.AskAPIKey(msg)
			if !ok {
				a.say("初期設定を中止しました(API キーが未入力です)")
				return false
			}
			key = strings.TrimSpace(key)
			if !validKey(key) {
				msg = "API キーの形が正しくありません。もう一度貼り付けてください。"
				continue
			}
			a.api.SetKey(key)
			credit, err := a.api.CheckKey(ctx, 30*time.Second)
			if errors.Is(err, errBadKey) {
				a.api.SetKey("")
				msg = "この API キーは " + name + " に受け付けられませんでした。\r\nキーを確かめて、もう一度貼り付けてください。"
				continue
			}
			if errors.Is(err, errKeyScope) {
				a.api.SetKey("")
				msg = "この API キーには、必要な権限が付いていません。\r\n" + svc.KeyHelp + "\r\nキーを作り直して、もう一度貼り付けてください。"
				continue
			}
			if err != nil {
				a.api.SetKey("")
				a.say("%s に接続できませんでした: %v", name, err)
				ui.Info(offline)
				return false
			}
			if err := saveAPIKey(svc, cfg.StateDir, key); err != nil {
				a.api.SetKey("")
				a.say("API キーを保存できませんでした: %v", err)
				return false
			}
			cfg.APIKey = key
			a.keyRejected = false
			a.say("API キーを保存しました。残高: $%s", formatMoney(credit))
			if credit <= 0 {
				ui.Info(noCredit)
			}
			break
		}
		credit, err := a.api.CheckKey(ctx, 30*time.Second)
		if errors.Is(err, errBadKey) || errors.Is(err, errKeyScope) {
			if errors.Is(err, errKeyScope) {
				a.say("保存されている API キーには、必要な権限が付いていません。入力し直してください")
				msg = "保存されている API キーには、必要な権限が付いていません。\r\n" + svc.KeyHelp + "\r\n新しい API キーを貼り付けてください。"
			} else {
				a.say("保存されている API キーが %s に受け付けられませんでした。入力し直してください", name)
				msg = "保存されている API キーは " + name + " に受け付けられませんでした。\r\n新しい API キーを貼り付けてください。"
			}
			cfg.APIKey = ""
			a.api.SetKey("")
			a.keyRejected = true
			continue
		}
		if err != nil {
			a.say("%s に接続できませんでした: %v", name, err)
			ui.Info(offline)
			return false
		}
		a.say("API キーは有効です。残高: $%s", formatMoney(credit))
		if credit <= 0 {
			ui.Info(noCredit)
		}
		break
	}

	// 2. SSH の鍵
	a.say("初期設定 2/3: SSH の鍵を確かめます")
	if _, err := exec.LookPath(cfg.SSHExe); err != nil {
		a.say("ssh が見つかりません: %s", cfg.SSHExe)
		ui.Info("ssh が見つかりません。\r\nWindows の「オプション機能」で「OpenSSH クライアント」を追加してから、もう一度実行してください。\r\n" + cfg.SSHExe)
		return false
	}
	created, err := a.ensureSSHKey(ctx)
	if err != nil {
		a.say("%v", err)
		return false
	}
	if created {
		a.say("SSH の鍵を作りました: %s", cfg.KeyFile)
	}
	if svc.RegisterKey {
		added, err := a.ensureKeyRegistered(ctx)
		if err != nil {
			a.say("%v", err)
			return false
		}
		if added {
			a.say("SSH の公開鍵を %s に登録しました", name)
			if l, err := a.peek(ctx, 60*time.Second); err == nil && len(l.mine()) > 0 {
				a.say("注意: すでにある KataGo 用のインスタンスには、新しい鍵が入っていません。「破棄」を実行してから起動してください")
			}
		} else {
			a.say("SSH の公開鍵は %s に登録済みです", name)
		}
	} else {
		// 公開鍵は、GPU を借りるときに渡す(アカウントへの登録は要らない)。
		a.say("SSH の鍵は用意できています(公開鍵は、GPU を借りるときに %s へ渡します)", name)
		if created {
			if l, err := a.peek(ctx, 60*time.Second); err == nil && len(l.mine()) > 0 {
				a.say("注意: すでにある KataGo 用のインスタンスには、新しい鍵が入っていません。「破棄」を実行してから起動してください")
			}
		}
	}

	// 3. LizzieYzy
	a.say("初期設定 3/3: LizzieYzy を確かめます")
	if findLizzieJar(cfg.LizzieDir) == "" {
		dir := ""
		for _, c := range findLizzieDirs(cfg.Home) {
			if ui.Confirm("LizzieYzy が見つかりました。これを使いますか?\r\n\r\n" + c) {
				dir = c
				break
			}
		}
		msg := "LizzieYzy のフォルダ(lizzie-yzy～.jar のあるフォルダ)を選んでください。\r\n\r\n" +
			"まだ入れていない場合は、先に LizzieYzy をダウンロードして展開してください\r\n(Java 同梱の windows64.with.java 版):\r\n" + lizzieReleaseURL
		for dir == "" {
			d, ok := ui.PickFolder(msg)
			if !ok {
				a.say("初期設定を中止しました(LizzieYzy のフォルダが未設定です)")
				return false
			}
			if findLizzieJar(d) == "" {
				msg = "選んだフォルダに LizzieYzy(lizzie-yzy～.jar)がありません。\r\nもう一度選んでください。\r\n\r\n" + d
				continue
			}
			dir = d
		}
		if err := setIni(cfg.iniPath(), "LIZZIE_DIR", dir); err != nil {
			a.say("設定を保存できませんでした: %s", cfg.iniPath())
			return false
		}
		cfg.LizzieDir = dir
		a.say("LizzieYzy のフォルダ: %s", dir)
	}
	if len(cfg.LizzieCmd) == 0 {
		if _, _, err := lizzieProgram(cfg.LizzieDir); err != nil {
			a.say("%v", err)
			ui.Info(err.Error())
			return false
		}
	}
	command := engineCommand(cfg)
	st, err := lizzieEngineState(cfg.LizzieDir, command)
	if err != nil {
		a.say("%v", err)
		ui.Info(err.Error() + "\r\n\r\nLizzieYzy のエンジン設定に、次のコマンドを手で登録してください:\r\n" + command)
		return false
	}
	if !st.Registered {
		q := "LizzieYzy にエンジン「" + engineName + "」を登録します。\r\n\r\n" +
			"LizzieYzy が開いている場合は、先に閉じてください。\r\n登録しますか?"
		if !ui.Confirm(q) {
			a.say("初期設定を中止しました(LizzieYzy のエンジンが未登録です)")
			return false
		}
		makeDefault := true
		if st.Others > 0 {
			makeDefault = ui.Confirm(fmt.Sprintf("LizzieYzy には、ほかのエンジンが %d 件登録されています。\r\n\r\n「%s」を既定のエンジン(起動時に使うエンジン)にしますか?\r\n「いいえ」を選んだ場合は、LizzieYzy のエンジンの一覧から選んで使います。", st.Others, engineName))
		}
		if err := registerLizzieEngine(cfg.LizzieDir, command, makeDefault); err != nil {
			a.say("%v", err)
			ui.Info(err.Error() + "\r\n\r\nLizzieYzy のエンジン設定に、次のコマンドを手で登録してください:\r\n" + command)
			return false
		}
		a.say("LizzieYzy にエンジン「%s」を登録しました", engineName)
	} else {
		a.say("LizzieYzy のエンジンは登録済みです")
	}
	a.say("初期設定が終わりました。「起動」を押すと、GPU を借りて LizzieYzy を起動します")
	return true
}
