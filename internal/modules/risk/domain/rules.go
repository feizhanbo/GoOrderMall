package domain

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

type Rule struct {
	Code, Dimension, Action, Status string
	Window, Maximum                 int
	Config                          []byte
}

// Validate rejects missing, duplicate, disabled and unconfirmed policy definitions.
func Validate(rules []Rule) error {
	expected := map[string]struct {
		dimension, action string
		window, maximum   int
	}{
		"AUTH_IP": {"IP", "LIMIT", 60, 30}, "REGISTER_IP": {"IP", "LIMIT", 3600, 10}, "PASSWORD_FAILURE": {"ACCOUNT", "COOLDOWN", 900, 5},
	}
	if len(rules) != 3 {
		return errors.New("risk requires three confirmed rules")
	}
	for _, r := range rules {
		e, ok := expected[r.Code]
		if !ok || r.Dimension != e.dimension || r.Action != e.action || r.Window != e.window || r.Maximum != e.maximum || r.Status != "ENABLED" {
			return errors.New("invalid required risk rule")
		}
		var cfg struct {
			Realms   []string `json:"realms"`
			Scenes   []string `json:"scenes"`
			Cooldown int      `json:"cooldown_seconds"`
		}
		decoder := json.NewDecoder(bytes.NewReader(r.Config))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&cfg) != nil || decoder.Decode(new(interface{})) != io.EOF {
			return errors.New("invalid risk rule config")
		}
		if len(cfg.Realms) != 2 || cfg.Realms[0] != "USER" || cfg.Realms[1] != "ADMIN" {
			return errors.New("invalid risk realms")
		}
		want := []string{"REGISTER", "LOGIN", "REFRESH"}
		cooldown := 0
		if r.Code == "REGISTER_IP" {
			want = []string{"REGISTER"}
		}
		if r.Code == "PASSWORD_FAILURE" {
			want = []string{"LOGIN"}
			cooldown = 900
		}
		if len(cfg.Scenes) != len(want) || cfg.Cooldown != cooldown {
			return errors.New("invalid risk scenes or cooldown")
		}
		for i, v := range want {
			if cfg.Scenes[i] != v {
				return errors.New("invalid risk scene")
			}
		}
		delete(expected, r.Code)
	}
	return nil
}
