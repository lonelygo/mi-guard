package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/lonelygo/mi-guard/internal/guard"
	"github.com/lonelygo/mi-guard/internal/history"
)

func TestResolveEgressTarget(t *testing.T) {
	const privateNode = "https://example.invalid/private"
	const privateGroup = "/private/selector"
	targets := []guard.ExitTarget{
		{Group: privateGroup, Nodes: []string{"same", privateNode}},
		{Group: "chain", Chain: "tunnel", Current: "same"},
	}
	g, n, err := resolveEgressTarget(targets, dashboardLabel(privateGroup), dashboardLabel(privateNode))
	if err != nil || g != privateGroup || n != privateNode {
		t.Fatal("dashboard identifiers did not resolve to the exact group and member", err)
	}
	for _, tc := range []struct{ group, node string }{
		{"chain", privateNode}, {"missing group", "same"}, {privateGroup, "missing node"},
	} {
		if _, _, err := resolveEgressTarget(targets, tc.group, tc.node); err == nil {
			t.Errorf("accepted unobservable target %q %q", tc.group, tc.node)
		}
	}
	targets[0].Nodes = append(targets[0].Nodes, dashboardLabel(privateNode))
	if _, _, err := resolveEgressTarget(targets, dashboardLabel(privateGroup), dashboardLabel(privateNode)); err == nil {
		t.Fatal("a colliding display name resolved to an arbitrary member")
	}
	targets = append(targets, guard.ExitTarget{Group: dashboardLabel(privateGroup)})
	if _, _, err := resolveEgressTarget(targets, dashboardLabel(privateGroup), ""); err == nil {
		t.Fatal("a colliding display name resolved to an arbitrary group")
	}
}

func TestEgressAppDiagnostics(t *testing.T) {
	const sensitive = "https://example.invalid/?token=private"
	for _, tc := range []struct {
		err  error
		want string
	}{
		{guard.ErrExitChanged, "发生了变化"},
		{errors.Join(guard.ErrExitPersistence, history.ErrGoogleRegionSuperseded), "较新的观测"},
		{guard.ErrExitPersistence, "写入"},
		{guard.ErrExitConfiguration, "配置"},
		{guard.ErrExitNoPublicIP, "公网 IP"},
		{errors.Join(guard.ErrExitConfiguration, guard.ErrExitListener), "listeners"},
		{context.DeadlineExceeded, "超时"},
		{errors.Join(context.Canceled, guard.ErrExitRestore), "恢复"},
		{guard.ErrExitUnavailable, "无法核实"},
	} {
		got := exitDiagnostic(fmt.Errorf("%s: %w", sensitive, tc.err)).Error()
		if !strings.Contains(got, tc.want) || strings.Contains(got, sensitive) {
			t.Errorf("unexpected app diagnostic %q", got)
		}
	}
	if !cleanInterrupt(exitDiagnostic(context.Canceled)) {
		t.Fatal("normal cancellation is no longer clean")
	}
	for _, options := range []egressOptions{{list: true, group: "g"}, {list: true, node: "leaf"}, {node: "leaf"}} {
		err := writeEgress(context.Background(), io.Discard, "absent.yaml", options)
		if err == nil || !strings.Contains(err.Error(), "--list") {
			t.Errorf("missing argument error for %+v: %v", options, err)
		}
	}
	for _, tc := range []struct {
		options egressOptions
		want    string
	}{
		{egressOptions{list: true, googleCountry: true}, "--list"},
		{egressOptions{group: "direct", node: "a", googleCountry: true}, "--google-country"},
		{egressOptions{group: "direct", googleCountry: true}, "配置"},
	} {
		err := writeEgress(context.Background(), io.Discard, "absent.yaml", tc.options)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("options %+v returned %v, want %q", tc.options, err, tc.want)
		}
	}
}
