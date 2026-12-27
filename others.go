package main

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// otherServiceNotes は、いま選んでいるサービス以外に KataGo 用のインスタンスが残っていないかを調べ、
// 残っていれば知らせる文を返す(調べるだけで、何も変更しない)。
// API キーを設定していないサービスは飛ばす。キーを設定しているのに調べられなかったサービスは、
// 「残っていない」と区別がつくように、確かめられなかったことを知らせる。
func otherServiceNotes(ctx context.Context, defDir string, getenv func(string) string, cur *Config) []string {
	var notes []string
	for _, svc := range services {
		if svc == cur.svc() {
			continue
		}
		id := svc.ID
		env := func(k string) string {
			if k == "SERVICE" {
				return id
			}
			return getenv(k)
		}
		unknown := func() {
			notes = append(notes, fmt.Sprintf("注意: %s にインスタンスが残っていないかを確認できませんでした。%s でも GPU を借りている場合は、管理画面で確認してください: %s", svc.Name, svc.Name, svc.ConsoleURL))
		}
		cfg, _, err := loadConfigMode(defDir, env, true)
		if err != nil {
			unknown()
			continue
		}
		key, err := loadAPIKey(svc, cfg.StateDir, getenv)
		if errors.Is(err, errNoAPIKey) || (err == nil && key == "") {
			continue // このサービスは使っていない
		}
		if err != nil {
			unknown() // キーを設定しているのに読めない
			continue
		}
		cfg.APIKey = key
		cfg.WaitScale, cfg.OpScale = cur.WaitScale, cur.OpScale
		all, err := newProvider(cfg).ListInstances(ctx, 30*time.Second)
		if err != nil {
			unknown()
			continue
		}
		l := &listing{all: all, label: cfg.Label}
		running, disk := 0, 0.0
		mine := l.mine()
		for i := range mine {
			if !mine[i].stopped() {
				running++
			}
			disk += mine[i].monthlyDisk()
		}
		switch {
		case len(mine) == 0:
		case running > 0:
			notes = append(notes, fmt.Sprintf("【注意】%s にも KataGo 用のインスタンスがあり、停止していません(GPU の課金が続いている可能性があります)。止めるには、サービスを %s に切り替えて「停止」か「破棄」を実行してください", svc.Name, svc.Name))
		default:
			notes = append(notes, fmt.Sprintf("注意: %s にも KataGo 用のインスタンスが残っています(停止中。ディスク料金 月 $%s)。使わないときは、サービスを %s に切り替えて「破棄」を実行してください", svc.Name, formatMoney(disk), svc.Name))
		}
	}
	return notes
}
