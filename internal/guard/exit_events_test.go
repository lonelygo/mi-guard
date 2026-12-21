//go:build cgo

package guard

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/lonelygo/mi-guard/internal/config"
	"github.com/lonelygo/mi-guard/internal/history"
)

func TestExitNotificationsAreGroupedOptionalAndDurable(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		var log bytes.Buffer
		var ids []string
		store := history.New(t.TempDir()+"/e.json", 50, 1)
		r := Runner{Cfg: config.Config{Notifications: config.Notifications{Enabled: true, ExitChange: enabled}},
			Store: store, Log: slog.New(slog.NewTextHandler(&log, nil)),
			NotifyEvent: func(kind, title, body, id string) {
				if kind != "exit" || !strings.Contains(body, "a、b") || !strings.Contains(body, "1.1.1.1 → 8.8.8.8") || !strings.HasPrefix(id, "ip-") {
					t.Fatal(kind, title, body, id)
				}
				ids = append(ids, id)
			}}
		ctx := context.Background()
		for _, node := range []string{"b", "a"} {
			for i, ip := range []string{"1.1.1.1", "8.8.8.8"} {
				if err := store.RecordExit(ctx, history.ExitObservation{At: time.Now().Add(time.Duration(i-3) * time.Minute), Group: "direct", Node: node, IP: ip, Country: "US"}); err != nil {
					t.Fatal(err)
				}
			}
		}
		for range 2 {
			if err := r.dispatchExitChanges(ctx); err != nil {
				t.Fatal(err)
			}
		}
		if strings.Count(log.String(), "exit IP changed") != 1 || enabled && len(ids) != 1 || !enabled && len(ids) > 0 {
			t.Fatal(ids, log.String())
		}
	}
}
