package core

import "strings"

// SuggestField returns the known name closest to name (case-insensitive
// edit distance), or "" when none is close enough: at most 1 edit for
// short names and at most a third of the length for longer ones (max 3).
func SuggestField(name string, known []string) string {
	best, bestDist := "", 1<<30
	n := strings.ToLower(name)
	for _, k := range known {
		if k == name {
			continue
		}
		d := editDistance(n, strings.ToLower(k))
		if d < bestDist || (d == bestDist && k < best) {
			best, bestDist = k, d
		}
	}
	limit := len([]rune(name)) / 3
	if limit < 1 {
		limit = 1
	}
	if limit > 3 {
		limit = 3
	}
	if best == "" || bestDist > limit {
		return ""
	}
	return best
}

// editDistance is the Damerau-Levenshtein (optimal string alignment)
// distance, so a swap of two neighbouring letters counts as one edit.
func editDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	d := make([][]int, len(ra)+1)
	for i := range d {
		d[i] = make([]int, len(rb)+1)
		d[i][0] = i
	}
	for j := 0; j <= len(rb); j++ {
		d[0][j] = j
	}
	for i := 1; i <= len(ra); i++ {
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			d[i][j] = min(d[i-1][j]+1, d[i][j-1]+1, d[i-1][j-1]+cost)
			if i > 1 && j > 1 && ra[i-1] == rb[j-2] && ra[i-2] == rb[j-1] {
				d[i][j] = min(d[i][j], d[i-2][j-2]+1)
			}
		}
	}
	return d[len(ra)][len(rb)]
}

// GenericSpecKeys are the provider-independent keys of a unit's spec.
func GenericSpecKeys() []string {
	return []string{"provider", "enabled", "protected", "auto_repair", "depends_on", "health", "notify", "links"}
}

// GenericHealthKeys are the probe-independent keys of spec.health.
func GenericHealthKeys() []string {
	return []string{"type", "interval", "timeout", "failures", "start_period", "on_unhealthy"}
}
