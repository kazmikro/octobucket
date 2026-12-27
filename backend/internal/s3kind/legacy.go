package s3kind

import (
	"bytes"
	"encoding/json"
	"fmt"

	"octobucket/backend/internal/source"
)

var _ source.SettingsUpgrader = Kind{}

// UpgradeSettings moves the params of settings saved before providers
// declared them (Preset.Params) into Settings.Params: they were fields of
// their own next to the endpoint, named like the params. Other fields the
// settings do not know are dropped, as reading them always did. The
// endpoint was saved derived, so the connection reaches the same storage.
func (Kind) UpgradeSettings(p source.Provider, saved json.RawMessage) (json.RawMessage, bool, error) {
	var top map[string]json.RawMessage
	if len(saved) == 0 || bytes.Equal(bytes.TrimSpace(saved), []byte("null")) {
		return saved, false, nil
	}
	if err := json.Unmarshal(saved, &top); err != nil {
		return nil, false, fmt.Errorf("S3 settings: %w", err)
	}
	var legacy []string
	for key := range top {
		if !isSettingsField(key) {
			legacy = append(legacy, key)
		}
	}
	if len(legacy) == 0 {
		return saved, false, nil
	}
	s, err := DecodeSettings(saved)
	if err != nil {
		return nil, false, err
	}
	var params []Param
	if sp, ok := p.(Provider); ok {
		params = sp.Preset().Params
	}
	for _, pa := range params {
		var v string
		if json.Unmarshal(top[pa.ID], &v) != nil || v == "" {
			continue
		}
		if _, set := s.Params[pa.ID]; set {
			continue
		}
		if s.Params == nil {
			s.Params = make(map[string]string, len(params))
		}
		s.Params[pa.ID] = v
	}
	upgraded, err := json.Marshal(s)
	if err != nil {
		return nil, false, err
	}
	return upgraded, true, nil
}

// isSettingsField reports whether key is a field of Settings in JSON.
func isSettingsField(key string) bool {
	switch key {
	case "endpoint", "region", "accessKeyId", "params", "pathStyle", "caCert", "insecureTls":
		return true
	}
	return false
}
