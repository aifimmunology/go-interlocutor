package interlocutor

import "strings"

// parseETags flattens If-Match / If-None-Match header values into bare tag
// values, dropping quotes and the weak-validator prefix.
func parseETags(headerValues []string) []string {
	var out []string
	for _, h := range headerValues {
		for _, p := range strings.Split(h, ",") {
			p = strings.TrimSpace(p)
			p = strings.TrimPrefix(p, "W/")
			p = strings.Trim(p, `"`)
			if p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
