package main

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"unicode"
)

// 日本語の文字(かな・漢字・日本語の記号・全角の英数字)かどうか。
func jaRune(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana) ||
		(r >= 0x3000 && r <= 0x303f) || r == 0x30fb || r == 0x30fc || (r >= 0xff00 && r <= 0xffef)
}

func hasJa(s string) bool { return strings.IndexFunc(s, jaRune) >= 0 }

// 訳さない文言(言語の名前そのもの)。
var langKeep = map[string]bool{"日本語": true}

// 書式を自動で訳す関数(1 番目の引数が日本語の書式)。
var langAuto = map[string]bool{"tr": true, "trf": true, "errf": true, "say": true, "Say": true, "bad": true, "msgErr": true}

// パッケージの変数として置く文言の項目。使う側で tr を通す。
var langFields = map[string]bool{"KeyHelp": true, "ResumeHint": true, "BootHint": true, "NoOfferHint": true}

type langUse struct {
	Key   string   `json:"key"`
	Where []string `json:"where"`
}

// scanLang は、テスト以外のソースから日本語の文言を集める。決まりに反する箇所は problems に入れる。
func scanLang(t *testing.T) (keys map[string][]string, problems []string) {
	t.Helper()
	keys = map[string][]string{}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") || name == "lang_en.go" || name == "lang.go" {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		var stack []ast.Node
		pos := func(n ast.Node) string { p := fset.Position(n.Pos()); return fmt.Sprintf("%s:%d", p.Filename, p.Line) }
		inFunc := func() bool {
			for _, n := range stack {
				switch n.(type) {
				case *ast.FuncDecl, *ast.FuncLit:
					return true
				}
			}
			return false
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if n == nil {
				stack = stack[:len(stack)-1]
				return true
			}
			stack = append(stack, n)
			switch x := n.(type) {
			case *ast.CallExpr:
				fn := callName(x)
				if (fn == "tr" || fn == "trf" || fn == "errf") && len(x.Args) > 0 {
					if !inFunc() {
						problems = append(problems, pos(x)+": パッケージの変数の初期化で "+fn+" を呼んでいます(言語が決まる前に動きます)")
					}
					if _, ok := constString(x.Args[0]); !ok && !forwards(x.Args[0]) {
						problems = append(problems, pos(x)+": "+fn+" の 1 番目の引数が文字列の定数ではありません")
					}
				}
			case *ast.SelectorExpr:
				if langFields[x.Sel.Name] {
					parent := stack[len(stack)-2]
					if c, ok := parent.(*ast.CallExpr); !ok || callName(c) != "tr" || len(c.Args) == 0 || c.Args[0] != ast.Expr(x) {
						problems = append(problems, pos(x)+": "+x.Sel.Name+" を tr を通さずに使っています")
					}
				}
			case *ast.BasicLit:
				if x.Kind != token.STRING {
					return true
				}
				v, err := strconv.Unquote(x.Value)
				if err != nil || !hasJa(v) || langKeep[v] {
					return true
				}
				// 文字列の定数だけをつないだ式は、まとめて 1 つの文言として扱う。
				top := ast.Expr(x)
				i := len(stack) - 2
				for ; i >= 0; i-- {
					b, ok := stack[i].(*ast.BinaryExpr)
					if !ok || b.Op != token.ADD {
						break
					}
					if _, ok := constString(b); !ok {
						problems = append(problems, pos(x)+": 日本語の文言を値とつないでいます(trf の書式にしてください): "+short(v))
						return true
					}
					top = b
				}
				if top != ast.Expr(x) && leftmostLit(top) != x {
					return true // つないだ式は、先頭の定数のところで 1 回だけ数える
				}
				key, _ := constString(top)
				switch p := stack[i].(type) {
				case *ast.CallExpr:
					if langAuto[callName(p)] && len(p.Args) > 0 && p.Args[0] == top {
						keys[key] = append(keys[key], pos(x))
						return true
					}
				case *ast.KeyValueExpr:
					if id, ok := p.Key.(*ast.Ident); ok && langFields[id.Name] && p.Value == top {
						keys[key] = append(keys[key], pos(x))
						return true
					}
				}
				problems = append(problems, pos(x)+": 日本語の文言が tr / trf / errf / say を通っていません: "+short(v))
			}
			return true
		})
	}
	return keys, problems
}

// forwards は、訳す関数に定数でない値を渡してよい場合かどうか。
// 受け取った書式をそのまま渡す関数の中(引数の名前が format)と、パッケージの変数に置いた文言の項目だけを認める。
func forwards(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name == "format"
	case *ast.SelectorExpr:
		return langFields[x.Sel.Name]
	}
	return false
}

func callName(c *ast.CallExpr) string {
	switch f := c.Fun.(type) {
	case *ast.Ident:
		return f.Name
	case *ast.SelectorExpr:
		return f.Sel.Name
	}
	return ""
}

// constString は、文字列の定数だけでできた式の値を返す。
func constString(e ast.Expr) (string, bool) {
	switch x := e.(type) {
	case *ast.BasicLit:
		if x.Kind != token.STRING {
			return "", false
		}
		v, err := strconv.Unquote(x.Value)
		return v, err == nil
	case *ast.BinaryExpr:
		if x.Op != token.ADD {
			return "", false
		}
		a, ok1 := constString(x.X)
		b, ok2 := constString(x.Y)
		return a + b, ok1 && ok2
	case *ast.ParenExpr:
		return constString(x.X)
	}
	return "", false
}

func leftmostLit(e ast.Expr) *ast.BasicLit {
	for {
		switch x := e.(type) {
		case *ast.BinaryExpr:
			e = x.X
		case *ast.ParenExpr:
			e = x.X
		case *ast.BasicLit:
			return x
		default:
			return nil
		}
	}
}

func short(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r", ""), "\n", "⏎")
	if r := []rune(s); len(r) > 50 {
		return string(r[:50]) + "…"
	}
	return s
}

// 日本語の文言は、どれも訳せる形(tr / trf / errf / say など)で書かれている。
func TestLangEveryMessageIsTranslatable(t *testing.T) {
	keys, problems := scanLang(t)
	for _, p := range problems {
		t.Error(p)
	}
	// KG_DUMP_KEYS にファイル名を入れると、文言の一覧を書き出す(対訳を作るときに使う)。
	if path := os.Getenv("KG_DUMP_KEYS"); path != "" {
		var list []langUse
		for k, w := range keys {
			list = append(list, langUse{k, w})
		}
		sort.Slice(list, func(i, j int) bool { return list[i].Where[0] < list[j].Where[0] })
		b, _ := json.MarshalIndent(list, "", " ")
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// 対訳の表は、使われている文言と過不足なく対応している。
func TestLangEnglishTableIsComplete(t *testing.T) {
	keys, _ := scanLang(t)
	var missing, stale []string
	for k, w := range keys {
		if _, ok := enText[k]; !ok {
			missing = append(missing, w[0]+": "+short(k))
		}
	}
	for k := range enText {
		if _, ok := keys[k]; !ok {
			stale = append(stale, short(k))
		}
	}
	sort.Strings(missing)
	sort.Strings(stale)
	if len(missing) > 0 {
		t.Errorf("英語の対訳がない文言が %d 件あります:\n%s", len(missing), strings.Join(missing, "\n"))
	}
	if len(stale) > 0 {
		t.Errorf("使われていない対訳が %d 件あります:\n%s", len(stale), strings.Join(stale, "\n"))
	}
}

var reVerb = regexp.MustCompile(`%(\[(\d+)\])?[-+# 0]*(\d+|\*)?(\.(\d+|\*))?([a-zA-Z%])`)

// verbs は、書式が使う値を「何番目の値を、どの形で」の一覧にする。
func verbs(format string) []string {
	var out []string
	next := 1
	for _, m := range reVerb.FindAllStringSubmatch(format, -1) {
		if m[6] == "%" {
			continue
		}
		n := next
		if m[2] != "" {
			n, _ = strconv.Atoi(m[2])
		}
		next = n + 1
		out = append(out, fmt.Sprintf("%d%%%s", n, strings.TrimPrefix(m[0], "%"+m[1]))) // 幅や精度も合わせる
	}
	sort.Strings(out)
	return out
}

// 英語の書式は、日本語と同じ値を同じ形で使う。日本語の文字は残っていない。
func TestLangEnglishFormatsMatch(t *testing.T) {
	for ja, en := range enText {
		if a, b := verbs(ja), verbs(en); strings.Join(a, ",") != strings.Join(b, ",") {
			t.Errorf("書式が合いません: %q → %q (%v / %v)", short(ja), short(en), a, b)
		}
		if hasJa(en) {
			t.Errorf("英語の対訳に日本語の文字が残っています: %q", short(en))
		}
		if strings.Count(ja, "\r\n") != strings.Count(en, "\r\n") && strings.Contains(ja, "\r\n") != strings.Contains(en, "\r\n") {
			t.Errorf("改行の形が合いません: %q → %q", short(ja), short(en))
		}
		if strings.TrimSpace(en) == "" && strings.TrimSpace(ja) != "" {
			t.Errorf("英語の対訳が空です: %q", short(ja))
		}
	}
}

func TestLangVerbs(t *testing.T) {
	for _, c := range []struct{ f, want string }{
		{"%s は %d 件", "1%s,2%d"},
		{"%[2]d items in %[1]s", "1%s,2%d"},
		{"100%% %.2f", "1%.2f"},
		{"%s %[1]s %v", "1%s,1%s,2%v"},
	} {
		if got := strings.Join(verbs(c.f), ","); got != c.want {
			t.Errorf("verbs(%q) = %s, want %s", c.f, got, c.want)
		}
	}
}

func TestLangSelection(t *testing.T) {
	defer setLang(langJA)
	dir := t.TempDir()
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	initLang(dir, env(nil))
	if lang() != osLang() {
		t.Errorf("指定がないとき: %v", lang())
	}
	if err := os.WriteFile(filepath.Join(dir, "katago-gaas.ini"), []byte("ui_lang = EN\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	initLang(dir, env(nil))
	if lang() != langEN {
		t.Errorf("設定ファイルで en: %v", lang())
	}
	initLang(dir, env(map[string]string{"UI_LANG": "ja"}))
	if lang() != langJA {
		t.Errorf("環境変数が優先: %v", lang())
	}
	// 誤った値は無視して、次の候補を見る。
	initLang(dir, env(map[string]string{"UI_LANG": "fr"}))
	if lang() != langEN {
		t.Errorf("誤った環境変数: %v", lang())
	}
	other := t.TempDir()
	initLang(dir, env(map[string]string{"KATAGO_GAAS_STATE_DIR": other}))
	if lang() != osLang() {
		t.Errorf("設定のフォルダを環境変数で変えたとき: %v", lang())
	}
}
