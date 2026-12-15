package budget

import (
	"encoding/json"
	"errors"
)

type savedLedger struct {
	Config                                    Config
	Spent, WebReserve, Unconfirmed, OverLimit int
	FinalReason                               string
	Actions                                   map[string]Usage
}

func (s Snapshot) MarshalJSON() ([]byte, error) {
	l := s.ledger
	if l == nil {
		return []byte("null"), nil
	}
	return json.Marshal(savedLedger{*l.config, l.spent, l.webReserve, l.unconfirmed, l.overLimit, l.finalReason, l.actions})
}

func (s *Snapshot) UnmarshalJSON(data []byte) error {
	var v *savedLedger
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	if v == nil {
		*s = Snapshot{}
		return nil
	}
	for _, action := range []string{Prepare, ModelRequest, LocalTool, InternalTool, MCPConnect, MCPListTools, MCPTool, WebSearch} {
		if v.Config.Weights[action] <= 0 {
			return errors.New("invalid checkpoint budget weight")
		}
	}
	if v.Actions == nil || v.WebReserve != 0 || v.Unconfirmed < 0 || v.OverLimit < 0 || v.Spent < 0 || v.Config.Credits <= 0 {
		return errors.New("invalid checkpoint budget")
	}
	total := 0
	for k, u := range v.Actions {
		if v.Config.Weights[k] <= 0 || u.Count < 0 || u.Credits != u.Count*v.Config.Weights[k] {
			return errors.New("invalid checkpoint usage")
		}
		total += u.Credits
	}
	if total != v.Spent {
		return errors.New("checkpoint spend mismatch")
	}
	s.ledger = &Ledger{config: &v.Config, spent: v.Spent, unconfirmed: v.Unconfirmed, overLimit: v.OverLimit, finalReason: v.FinalReason, actions: v.Actions}
	return nil
}
