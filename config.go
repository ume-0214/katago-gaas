package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const consoleURL = "https://console.vast.ai/instances/"

// Config は実行時の設定。既定値 < 設定ファイル(katago-gaas.ini) < 環境変数 の順で決まる。
type Config struct {
	APIBase string // 例: https://console.vast.ai/api
	APIKey  string

	Label string
	Image string

	DiskGB             int
	MaxPrice           string // GPU の1時間あたりの上限(ドル)
	MaxStoragePrice    string // ディスクの 1GB・1か月あたりの上限(ドル)
	IdleLimitMin       int    // GPU がこの分数使われなければ自動停止
	MaxHours           int    // 起動からこの時間で自動停止
	BootTimeoutSec     int    // 新しく借りたときの起動待ちの上限
	ResumeTimeoutSec   int    // 再開待ちの上限
	UsageHoursPerMonth int    // 候補の順位付けに使う、月あたりの想定利用時間
	GPUNames           []string
	GPU                string // 画面で選んだ GPU の種類(gpuPresets の Name)
	GPUCustom          bool   // GPU_NAMES で検索する名前を直接指定している(画面の選択は使わない)
	ExcludeCountries   []string

	Home       string // ホームフォルダ(SSH の鍵や設定を置く場所の基準)
	StateDir   string // 設定・ロック・中止の合図・避けるマシンの記録・ログを置くフォルダ
	SSHExe     string
	SSHConf    string
	KnownHosts string
	KeyFile    string

	LizzieDir string
	LizzieCmd []string // LizzieDir からの相対パス(または絶対パス)と引数。空なら LizzieDir の中から探す

	// 結果が不明な「借りる要求」の記録の有効期間。0 なら既定(pendingTTL)。
	PendingTTL time.Duration

	// 待ち時間の倍率(テストで縮める)。WaitScale は待ち・期限、OpScale は1回の通信や SSH の制限時間。
	WaitScale float64
	OpScale   float64
}

func (c *Config) wait(d time.Duration) time.Duration { return scale(d, c.WaitScale) }
func (c *Config) op(d time.Duration) time.Duration   { return scale(d, c.OpScale) }

func scale(d time.Duration, f float64) time.Duration {
	if f <= 0 || f == 1 {
		return d
	}
	r := time.Duration(float64(d) * f)
	if r < time.Millisecond {
		r = time.Millisecond
	}
	return r
}

func (c *Config) startLockPath() string   { return filepath.Join(c.StateDir, ".start.lock") }
func (c *Config) sessionLockPath() string { return filepath.Join(c.StateDir, ".session.lock") }
func (c *Config) cancelFlagPath() string  { return filepath.Join(c.StateDir, ".cancel") }
func (c *Config) badMachinesPath() string { return filepath.Join(c.StateDir, "bad_machines.txt") }
func (c *Config) createLogPath() string   { return filepath.Join(c.StateDir, "last_create_error.log") }
func (c *Config) logPath() string         { return filepath.Join(c.StateDir, "katago-gaas.log") }
func (c *Config) iniPath() string         { return filepath.Join(c.StateDir, "katago-gaas.ini") }

// apiKeyStorePath は、初期設定で入力された API キーの保存先(Windows ではユーザーごとに暗号化して保存する)。
func apiKeyStorePath(stateDir string) string { return filepath.Join(stateDir, "api_key.dat") }

// defaultStateDir は設定・ログなどを置く既定のフォルダ。
// Windows では %LOCALAPPDATA%\katago-gaas、それ以外ではホームの .katago-gaas。
func defaultStateDir(getenv func(string) string) (string, error) {
	if runtime.GOOS == "windows" {
		if v := getenv("LOCALAPPDATA"); v != "" {
			return filepath.Join(v, "katago-gaas"), nil
		}
	}
	home, err := homeDir(getenv)
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".katago-gaas"), nil
}

func homeDir(getenv func(string) string) (string, error) {
	if v := getenv("KATAGO_GAAS_HOME"); v != "" {
		return v, nil
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("ホームフォルダが分かりません: %w", err)
	}
	return h, nil
}

var (
	rePosInt  = regexp.MustCompile(`^[1-9][0-9]*$`)
	reDecimal = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)
	// label と image は API に渡すだけだが、設定の書き間違いを早めに見つけるため形を確かめる。
	reLabel = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	reImage = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/:@-]{0,254}$`)
)

// readIni は KEY=VALUE 形式の設定ファイルを読む。無ければ空を返す。
// lenient のときは、読めない行を飛ばして読めた分だけ返す(エラーは最初の1件を返す)。
func readIni(path string, lenient bool) (map[string]string, error) {
	var firstErr error
	m := map[string]string{}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, fmt.Errorf("設定ファイルを読めません: %s", path)
	}
	if !plainText(data) {
		// メモ帳以外で作ると UTF-16 になっていることがある。読み違えないよう、扱わない。
		return m, fmt.Errorf("%s の文字コードを読めません(UTF-8 で保存し直してください)", path)
	}
	sc := bufio.NewScanner(bytes.NewReader(data))
	n := 0
	for sc.Scan() {
		n++
		line := strings.TrimSpace(strings.TrimPrefix(sc.Text(), "\ufeff"))
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			// 行の中身は表示しない(書き間違えた行に API キーなどが含まれていることがある)。
			err := fmt.Errorf("%s の %d 行目を読めません(KEY=VALUE の形で書いてください)", path, n)
			if !lenient {
				return nil, err
			}
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		m[strings.ToUpper(strings.TrimSpace(k))] = strings.TrimSpace(v)
	}
	if err := sc.Err(); err != nil {
		if !lenient {
			return nil, err
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	return m, firstErr
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// loadConfig は設定を読み込んで形式を確かめる。defDir は設定・ログなどを置く既定のフォルダ
// (環境変数 KATAGO_GAAS_STATE_DIR があればそちらを使う)。
// getenv は環境変数の取得(テストで差し替える)。API キーはここでは読まない。
func loadConfig(defDir string, getenv func(string) string) (*Config, error) {
	c, _, err := loadConfigMode(defDir, getenv, false)
	return c, err
}

// loadConfigMode は loadConfig の本体。
// lenient のときは、誤りのある項目を既定値に置き換えて先へ進み、置き換えた理由を warns で返す。
// 停止・破棄・状態表示は、設定ファイルを書き損じていても実行できなければならないので、こちらを使う。
func loadConfigMode(defDir string, getenv func(string) string, lenient bool) (cfg *Config, warns []string, err error) {
	stateDir := defDir
	if v := getenv("KATAGO_GAAS_STATE_DIR"); v != "" {
		stateDir = v
	}
	ini, err := readIni(filepath.Join(stateDir, "katago-gaas.ini"), lenient)
	if err != nil {
		if !lenient {
			return nil, nil, err
		}
		warns = append(warns, err.Error())
	}
	// bad は項目の誤りを扱う。lenient でなければエラーにし、lenient なら記録して既定値を使わせる。
	bad := func(format string, args ...any) error {
		e := fmt.Errorf(format, args...)
		if lenient {
			warns = append(warns, e.Error())
			return nil
		}
		return e
	}
	get := func(key, def string) string {
		if v := getenv(key); v != "" {
			return v
		}
		if v, ok := ini[key]; ok && v != "" {
			return v
		}
		return def
	}

	home, err := homeDir(getenv)
	if err != nil {
		return nil, warns, err
	}
	sshDef := "ssh"
	if runtime.GOOS == "windows" {
		root := getenv("SystemRoot")
		if root == "" {
			root = `C:\Windows`
		}
		sshDef = filepath.Join(root, "System32", "OpenSSH", "ssh.exe")
	}

	// GPU の種類。料金の上限と、vast.ai で探す名前の既定値は、種類ごとに決まる。
	preset, ok := findGPUPreset(get("GPU", gpuPresets[0].Name))
	if !ok {
		if err := bad("GPU は %s のどれかで指定してください: %s", gpuPresetNames(" / "), get("GPU", "")); err != nil {
			return nil, warns, err
		}
		preset = gpuPresets[0]
	}

	c := &Config{
		GPU:              preset.Name,
		GPUCustom:        get("GPU_NAMES", "") != "",
		APIBase:          strings.TrimRight(get("VAST_API_BASE", "https://console.vast.ai/api"), "/"),
		Label:            get("KATAGO_LABEL", "katago"),
		Image:            get("KATAGO_IMAGE", "nvidia/cuda:12.8.1-cudnn-runtime-ubuntu22.04"),
		MaxPrice:         get("MAX_PRICE", preset.MaxPrice),
		MaxStoragePrice:  get("MAX_STORAGE_PRICE", "0.25"),
		GPUNames:         splitList(get("GPU_NAMES", strings.Join(preset.Names, ","))),
		ExcludeCountries: splitList(get("EXCLUDE_COUNTRIES", "CN")),
		Home:             home,
		StateDir:         stateDir,
		SSHExe:           get("SSH_EXE", sshDef),
		SSHConf:          filepath.Join(home, ".ssh", "katago_gaas.conf"),
		KnownHosts:       filepath.Join(home, ".ssh", "known_hosts_katago_gaas"),
		KeyFile:          get("SSH_KEY", filepath.Join(home, ".ssh", "vast_ed25519")),
		LizzieDir:        get("LIZZIE_DIR", filepath.Join(home, "LizzieYzy", "2023-06-15-windows64")),
		WaitScale:        1,
		OpScale:          1,
	}

	if !safeAPIBase(c.APIBase) {
		// API キーを付けて送るので、暗号化されない接続先は受け付けない。
		if err := bad("VAST_API_BASE は vast.ai の https:// の接続先である必要があります"); err != nil {
			return nil, warns, err
		}
		c.APIBase = "https://console.vast.ai/api"
	}

	ints := []struct {
		key, def string
		dst      *int
	}{
		{"DISK_GB", strconv.Itoa(minDiskGB), &c.DiskGB},
		{"IDLE_LIMIT_MIN", "30", &c.IdleLimitMin},
		{"MAX_HOURS", "6", &c.MaxHours},
		{"BOOT_TIMEOUT_SEC", "420", &c.BootTimeoutSec},
		{"RESUME_TIMEOUT_SEC", "120", &c.ResumeTimeoutSec},
		{"USAGE_HOURS_PER_MONTH", "20", &c.UsageHoursPerMonth},
	}
	for _, it := range ints {
		v := get(it.key, it.def)
		if !rePosInt.MatchString(v) || len(v) > 6 {
			if err := bad("%s は正の整数で指定してください: %s", it.key, v); err != nil {
				return nil, warns, err
			}
			v = it.def
		}
		*it.dst, _ = strconv.Atoi(v)
	}
	if c.DiskGB < minDiskGB {
		c.DiskGB = minDiskGB // これより小さく頼んでも、割り当ても課金も minDiskGB になる
	}
	for _, it := range []struct {
		key, def string
		dst      *string
	}{{"MAX_PRICE", preset.MaxPrice, &c.MaxPrice}, {"MAX_STORAGE_PRICE", "0.25", &c.MaxStoragePrice}} {
		if !reDecimal.MatchString(*it.dst) {
			if err := bad("%s は数値で指定してください: %s", it.key, *it.dst); err != nil {
				return nil, warns, err
			}
			*it.dst = it.def
		}
	}
	if !reLabel.MatchString(c.Label) {
		if err := bad("KATAGO_LABEL に使えるのは英数字と . _ - だけです: %s", c.Label); err != nil {
			return nil, warns, err
		}
		c.Label = "katago"
	}
	if !reImage.MatchString(c.Image) {
		if err := bad("KATAGO_IMAGE の形式が正しくありません: %s", c.Image); err != nil {
			return nil, warns, err
		}
		c.Image = "nvidia/cuda:12.8.1-cudnn-runtime-ubuntu22.04"
	}
	if len(c.GPUNames) == 0 {
		if err := bad("GPU_NAMES が空です"); err != nil {
			return nil, warns, err
		}
		c.GPUNames = append([]string(nil), preset.Names...)
		c.GPUCustom = false
	}
	return c, warns, nil
}

// minDiskGB は、借りるディスクの最小の容量(GB)。
// vast.ai に 4 GB で頼んだところ、8 GB が割り当てられて 8 GB 分が課金された(2026 年 12 月の実測)。
// 見積もりと表示を実際の課金に合わせるため、これより小さい指定は切り上げる。
const minDiskGB = 8

// gpuPreset は、画面で選べる GPU の種類。
type gpuPreset struct {
	Name     string   // 画面と設定ファイル(GPU=)での名前
	Names    []string // vast.ai で探すときの名前
	MaxPrice string   // 1時間あたりの料金の上限(ドル)の既定値
}

// 上限は 2026 年 12 月の相場(最安〜中央値)に少し余裕を足した値。
var gpuPresets = []gpuPreset{
	{"RTX 3090", []string{"RTX 3090", "RTX 3090 Ti"}, "0.30"},
	{"RTX 4090", []string{"RTX 4090"}, "0.60"},
	{"RTX 5090", []string{"RTX 5090"}, "0.90"},
}

func findGPUPreset(name string) (gpuPreset, bool) {
	for _, p := range gpuPresets {
		if strings.EqualFold(strings.TrimSpace(name), p.Name) {
			return p, true
		}
	}
	return gpuPreset{}, false
}

func gpuPresetNames(sep string) string {
	var names []string
	for _, p := range gpuPresets {
		names = append(names, p.Name)
	}
	return strings.Join(names, sep)
}

// gpuLabel は、いま借りる対象にしている GPU の呼び名(表示用)。
func (c *Config) gpuLabel() string {
	if c.GPUCustom || c.GPU == "" {
		return strings.Join(c.GPUNames, " / ")
	}
	return c.GPU
}

// keepGPUHint は、いまあるインスタンス(GPU 名 have)をそのまま使いたいときの直し方の案内。
// 画面の選択肢や設定ファイルに実在する名前だけを案内する。
func (c *Config) keepGPUHint(have string) string {
	if !c.GPUCustom {
		for _, p := range gpuPresets {
			for _, n := range p.Names {
				if strings.EqualFold(strings.TrimSpace(have), n) {
					return "いまの GPU を使うには、GPU の選択を " + p.Name + " に戻してください"
				}
			}
		}
	}
	return "いまの GPU(" + have + ")を使うには、設定ファイルの GPU と GPU_NAMES を見直してください"
}

// matchesGPU は、インスタンスの GPU が、いま借りる対象にしている種類かどうか。
// 名前が分からないときは、違うとは判断しない。
func (c *Config) matchesGPU(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return true
	}
	for _, n := range c.GPUNames {
		if strings.EqualFold(n, name) {
			return true
		}
	}
	return false
}

// plainText は、UTF-8 の文章として読めるか(UTF-16 などではないか)を確かめる。
func plainText(b []byte) bool {
	return utf8.Valid(b) && !bytes.ContainsRune(b, 0)
}

// safeAPIBase は、API キーを送ってよい接続先かどうか。
// vast.ai への https か、この PC 自身(試験用)への http だけを認める
// (書き間違えた接続先に API キーを送らないため)。
func safeAPIBase(base string) bool {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" || u.User != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	switch u.Scheme {
	case "https":
		return h == "vast.ai" || strings.HasSuffix(h, ".vast.ai")
	case "http":
		return h == "127.0.0.1" || h == "localhost" || h == "::1"
	}
	return false
}

// errNoAPIKey は「API キーがまだ設定されていない」ことを表す。
var errNoAPIKey = errors.New("vast.ai の API キーが設定されていません")

// loadAPIKey は vast.ai の API キーを読む。優先順は次のとおり。
//  1. 環境変数 VAST_API_KEY
//  2. 環境変数 VAST_API_KEY_FILE が指すファイル
//  3. 初期設定で保存したキー(stateDir の api_key.dat)
//  4. ホーム\.config\vastai\vast_api_key(vastai コマンドと同じ場所)
//
// どこにも無ければ errNoAPIKey を返す。
func loadAPIKey(stateDir string, getenv func(string) string) (string, error) {
	if v := strings.TrimSpace(getenv("VAST_API_KEY")); v != "" {
		return v, nil
	}
	if path := getenv("VAST_API_KEY_FILE"); path != "" {
		// 値は表示しない(ファイル名の代わりにキーそのものを入れてしまう間違いがあり得る)。
		const what = "環境変数 VAST_API_KEY_FILE が指すファイル"
		b, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("vast.ai の API キーを読めません: %s", what)
		}
		return cleanKey(string(b), what)
	}
	// 保存したキーがあるのに読めないときは、ほかの場所の(古いかもしれない)キーで代用しない。
	store := apiKeyStorePath(stateDir)
	if b, err := os.ReadFile(store); err == nil {
		plain, err := unprotect(b)
		if err != nil {
			return "", fmt.Errorf("保存した vast.ai の API キーを読めません(初期設定でもう一度入力してください): %s", store)
		}
		return cleanKey(string(plain), store)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("保存した vast.ai の API キーを読めません: %s", store)
	}
	home, err := homeDir(getenv)
	if err != nil {
		return "", err
	}
	path := filepath.Join(home, ".config", "vastai", "vast_api_key")
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return "", errNoAPIKey
	}
	return readKeyFile(path)
}

func readKeyFile(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("vast.ai の API キーを読めません: %s", path)
	}
	return cleanKey(string(b), path)
}

func cleanKey(raw, path string) (string, error) {
	key := strings.TrimSpace(strings.TrimPrefix(raw, "\ufeff"))
	if !validKey(key) {
		return "", fmt.Errorf("vast.ai の API キーのファイルの中身が正しくありません: %s", path)
	}
	return key, nil
}

// validKey は API キーとして使える形かどうか(空でなく、空白や制御文字を含まない)。
func validKey(key string) bool {
	if key == "" || len(key) > 512 {
		return false
	}
	for _, r := range key {
		if r <= ' ' || r == 0x7f || r > 0x7e {
			return false
		}
	}
	return true
}

// saveAPIKey は API キーを stateDir に保存する(Windows ではユーザーごとに暗号化する)。
func saveAPIKey(stateDir, key string) error {
	if !validKey(key) {
		return errors.New("API キーの形が正しくありません")
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return err
	}
	enc, err := protect([]byte(key))
	if err != nil {
		return err
	}
	return writeFileAtomic(apiKeyStorePath(stateDir), enc, 0o600)
}

// writeFileAtomic は一時ファイルに書いてから置き換える(書きかけのファイルを残さない)。
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// setIni は設定ファイルの1項目を書き換える(無ければ足す)。ほかの行はそのまま残す。
func setIni(path, key, value string) error {
	if strings.ContainsAny(key+value, "\r\n") || strings.Contains(key, "=") {
		return errors.New("設定に使えない文字が含まれています")
	}
	var lines []string
	if b, err := os.ReadFile(path); err == nil {
		if !plainText(b) {
			return fmt.Errorf("%s の文字コードを読めません(UTF-8 で保存し直してください)", path)
		}
		text := strings.ReplaceAll(strings.TrimPrefix(string(b), "\ufeff"), "\r\n", "\n")
		lines = strings.Split(strings.TrimRight(text, "\n"), "\n")
		if len(lines) == 1 && lines[0] == "" {
			lines = nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	done := false
	for i, line := range lines {
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, ";") {
			continue
		}
		if k, _, ok := strings.Cut(t, "="); ok && strings.EqualFold(strings.TrimSpace(k), key) {
			if done {
				lines[i] = "# " + line // 同じ項目が重なっていたら、後ろのものは無効にする
				continue
			}
			lines[i] = key + "=" + value
			done = true
		}
	}
	if !done {
		lines = append(lines, key+"="+value)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return writeFileAtomic(path, []byte(strings.Join(lines, "\r\n")+"\r\n"), 0o600)
}
