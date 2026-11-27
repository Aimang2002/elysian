package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
)

var specKnown = map[string]bool{"provider": true, "enabled": true, "protected": true, "access_path": true,
	"access_check": true, "auto_repair": true, "depends_on": true, "health": true, "notify": true, "links": true}

var healthKnown = map[string]bool{"type": true, "interval": true, "timeout": true, "failures": true, "start_period": true, "on_unhealthy": true}

// UnmarshalJSON is the inverse of MarshalJSON: keys that are not generic
// spec fields are kept in Config, with JSON numbers normalized to int when
// integral (as YAML decoding would produce) so providers see the same data
// for JSON and YAML input.
func (s *Spec) UnmarshalJSON(b []byte) error {
	type plain Spec
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	rest, err := extraKeys(b, specKnown)
	if err != nil {
		return err
	}
	*s = Spec(p)
	s.Config = rest
	return nil
}

// UnmarshalJSON keeps probe-specific keys in Config (see Spec.UnmarshalJSON).
func (h *HealthSpec) UnmarshalJSON(b []byte) error {
	type plain HealthSpec
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	rest, err := extraKeys(b, healthKnown)
	if err != nil {
		return err
	}
	*h = HealthSpec(p)
	h.Config = rest
	return nil
}

func extraKeys(b []byte, known map[string]bool) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	var out map[string]any
	for k, v := range m {
		if known[k] {
			continue
		}
		if out == nil {
			out = map[string]any{}
		}
		nv, err := normalizeNumbers(v)
		if err != nil {
			return nil, fmt.Errorf("field %s: %w", k, err)
		}
		out[k] = nv
	}
	return out, nil
}

func normalizeNumbers(v any) (any, error) {
	switch x := v.(type) {
	case json.Number:
		if i, err := x.Int64(); err == nil && i >= math.MinInt && i <= math.MaxInt {
			return int(i), nil
		}
		f, err := x.Float64()
		if err != nil {
			return nil, err
		}
		return f, nil
	case map[string]any:
		for k, e := range x {
			n, err := normalizeNumbers(e)
			if err != nil {
				return nil, err
			}
			x[k] = n
		}
		return x, nil
	case []any:
		for i, e := range x {
			n, err := normalizeNumbers(e)
			if err != nil {
				return nil, err
			}
			x[i] = n
		}
		return x, nil
	}
	return v, nil
}
