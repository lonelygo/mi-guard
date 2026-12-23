package history

import (
	"context"
	"errors"
	"time"
)

// Control is separate from the bandwidth ledger and tenure format, so an older
// helper can continue to read those files during an upgrade. Automatic actions
// consult it again under the production write lock.
type Control struct {
	ManualNode       string    `json:"manualNode,omitempty"`
	Mode             string    `json:"mode,omitempty"`
	Node             string    `json:"node,omitempty"`
	Until            time.Time `json:"until,omitzero"`
	AllowHardFailure bool      `json:"allowHardFailure,omitempty"`
}

func (c Control) Active(now time.Time) Control {
	if c.Mode == "pin" && !now.Before(c.Until) {
		return Control{ManualNode: c.ManualNode}
	}
	return c
}

func (s *Store) Controls() (map[string]Control, error) {
	var out map[string]Control
	if _, err := readHistoryJSON(s.file+".controls.json", &out); err != nil {
		return nil, err
	}
	for g, c := range out {
		if g == "" || c.Mode != "" && c.Mode != "pause" && c.Mode != "pin" || c.Mode == "pin" && (c.Node == "" || c.Until.IsZero()) {
			return nil, errors.New("invalid selector control")
		}
		out[g] = c.Active(s.now())
	}
	return out, nil
}

func (s *Store) Control(name string) (Control, error) {
	all, err := s.Controls()
	return all[name], err
}

func (s *Store) UpdateControl(ctx context.Context, name string, update func(Control) Control) (Control, error) {
	var result Control
	err := s.WithLock(ctx, "controls", func() error {
		rows, err := s.Controls()
		if err != nil {
			return err
		}
		if rows == nil {
			rows = map[string]Control{}
		}
		result = update(rows[name])
		if result == (Control{}) {
			delete(rows, name)
		} else {
			rows[name] = result
		}
		return s.writeHistoryJSON(s.file+".controls.json", rows)
	})
	return result, err
}

func (s *Store) SelectionOrigin(ctx context.Context, name, node string, manual bool) error {
	_, err := s.UpdateControl(ctx, name, func(c Control) Control {
		if c.Mode == "pin" && c.Node != node {
			c = Control{}
		}
		c.ManualNode = ""
		if manual {
			c.ManualNode = node
		}
		return c
	})
	return err
}
