package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"
)

// 表示の言語。メッセージは日本語で書き、英語のときは対訳の表(lang_en.go の enText)で置き換える。
//
// 使い方:
//   - say / Say / bad の書式は、表示するときに自動で訳される(呼ぶ側は日本語の書式をそのまま渡す)。
//   - それ以外で日本語を使う箇所は、tr / trf / errf / msgErr のどれかを通す。
//   - パッケージの変数の初期化では tr を呼ばない(言語が決まる前に動くため)。使う側で tr を通すか、msgErr にする。
//
// 日本語の文言がこの決まりを守っていることと、対訳がそろっていることは、lang_test.go が確かめる。
type langID int32

const (
	langJA langID = iota
	langEN
)

var curLang atomic.Int32

func setLang(l langID) { curLang.Store(int32(l)) }
func lang() langID     { return langID(curLang.Load()) }

// code は設定ファイルに書く名前。
func (l langID) code() string {
	if l == langEN {
		return "en"
	}
	return "ja"
}

// parseLang は UI_LANG の値を読む。
func parseLang(s string) (langID, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "ja":
		return langJA, true
	case "en":
		return langEN, true
	}
	return langJA, false
}

// tr は日本語の文言を、いまの表示の言語にして返す。対訳が無ければ日本語のまま返す。
func tr(ja string) string {
	if lang() == langEN {
		if en, ok := enText[ja]; ok {
			return en
		}
	}
	return ja
}

// trf は書式を訳してから値を埋める。
func trf(format string, args ...any) string { return fmt.Sprintf(tr(format), args...) }

// errf は書式を訳してからエラーを作る(%w も使える)。
func errf(format string, args ...any) error { return fmt.Errorf(tr(format), args...) }

// msgErr は、パッケージの変数として置くエラー。文言は表示するときに訳す。
type msgErr string

func (e msgErr) Error() string { return tr(string(e)) }

// initLangFor は、設定のフォルダを調べてから initLang を呼ぶ(各コマンドとウィンドウの最初に呼ぶ)。
func initLangFor(getenv func(string) string) {
	dir, _ := defaultStateDir(getenv)
	initLang(dir, getenv)
}

// initLang は表示の言語を決める。環境変数 UI_LANG、設定ファイルの UI_LANG、Windows の表示言語の順に見る。
// 設定の読み込みで出るエラーも訳せるように、設定を読む前に呼ぶ。値の誤りはここでは扱わず、設定の読み込みが知らせる。
func initLang(defDir string, getenv func(string) string) {
	if l, ok := parseLang(getenv("UI_LANG")); ok {
		setLang(l)
		return
	}
	stateDir := defDir
	if v := getenv("KATAGO_GAAS_STATE_DIR"); v != "" {
		stateDir = v
	}
	if stateDir != "" {
		ini, _ := readIni(filepath.Join(stateDir, "katago-gaas.ini"), true)
		if l, ok := parseLang(ini["UI_LANG"]); ok {
			setLang(l)
			return
		}
	}
	setLang(osLang())
}
