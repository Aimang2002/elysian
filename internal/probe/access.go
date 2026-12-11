package probe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"time"

	"github.com/Aimang2002/elysian/internal/core"
)

// proxyName is what an frp proxy name looks like; maxDownNames bounds the
// names one result reports (SPEC-0013 B2: an access check reports states,
// not the content of whatever answered).
var proxyName = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,64}$`)

const maxDownNames = 20

// AccessResult is one run of an access path unit's access_check (ADR-0013
// section 3): the proxies the frpc admin API reports and those of them not
// running.
type AccessResult struct {
	Total int
	// Down lists the proxies whose status is not "running", sorted.
	Down []string
}

// CheckAccess asks the access_check endpoint once and applies its
// judgement. ignore names proxies whose state does not count (SPEC-0006:
// access_path_degraded may ignore samba). The error explains a failed
// probe or an unmet judgement; the result is valid when the endpoint
// answered. Like a health check, it never returns the text of the answer:
// errors name the kind of failure and the status code only.
func CheckAccess(ctx context.Context, c core.AccessCheck, ignore []string) (AccessResult, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.HTTP, nil)
	if err != nil {
		return AccessResult{}, err
	}
	client := &http.Client{Timeout: 3 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		return AccessResult{}, fmt.Errorf("access check %s: %s", c.HTTP, failure(err))
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return AccessResult{}, fmt.Errorf("access check %s: HTTP %d", c.HTTP, res.StatusCode)
	}
	switch c.Expect {
	case "frp_all_running":
		return frpAllRunning(res.Body, ignore)
	default:
		return AccessResult{}, fmt.Errorf("unknown access check %q", c.Expect)
	}
}

// frpAllRunning is the built-in judgement frp_all_running: the frpc admin
// API lists its proxies by protocol (tcp, udp, http, https, stcp, xtcp,
// sudp), each with a status; every proxy must be "running" and there must
// be at least one.
func frpAllRunning(r io.Reader, ignore []string) (AccessResult, error) {
	var doc map[string]json.RawMessage
	if err := json.NewDecoder(io.LimitReader(r, 1<<20)).Decode(&doc); err != nil {
		// Not the decoder's text: it quotes the answer.
		return AccessResult{}, errors.New("frpc admin API: the answer is not a JSON object")
	}
	type proxy struct {
		Name   string `json:"name"`
		Status string `json:"status"`
	}
	var out AccessResult
	running := 0
	for _, raw := range doc {
		var list []proxy
		if err := json.Unmarshal(raw, &list); err != nil {
			continue // not a proxy list (a field such as "version")
		}
		for _, p := range list {
			if p.Name == "" && p.Status == "" {
				continue
			}
			if !proxyName.MatchString(p.Name) {
				// Only names a proxy can have are reported (they appear in
				// alerts): the check reports states, not content.
				p.Name = "?"
			}
			if slices.Contains(ignore, p.Name) {
				continue
			}
			out.Total++
			if p.Status == "running" {
				running++
			} else {
				out.Down = append(out.Down, p.Name)
			}
		}
	}
	sort.Strings(out.Down)
	if len(out.Down) > maxDownNames {
		out.Down = append(out.Down[:maxDownNames], fmt.Sprintf("+%d", len(out.Down)-maxDownNames))
	}
	if out.Total == 0 {
		return out, fmt.Errorf("frpc admin API reports no proxies")
	}
	if running != out.Total {
		return out, fmt.Errorf("frpc: %d of %d proxies are running", running, out.Total)
	}
	return out, nil
}
