package netipc

import (
	"golang.org/x/net/publicsuffix"
	"strings"
)

// Only whole-label subdomains of a registrable name. An asterisk never
// authorizes the apex, a public suffix, discovery or the STUN service.
func ValidPattern(pattern string) bool {
	base, wild := strings.CutPrefix(pattern, "*.")
	if !ValidName(base) || len(pattern) > 253 || strings.HasSuffix(base, ".local") || strings.HasSuffix(base, ".internal") {
		return false
	}
	if !wild {
		return true
	}
	if _, e := publicsuffix.EffectiveTLDPlusOne(base); e != nil {
		return false
	}
	for _, reserved := range []string{"linkx.mushayu.com", "stun.cloudflare.com"} {
		if strings.HasSuffix(reserved, "."+base) {
			return false
		}
	}
	return true
}
func MatchName(pattern, name string) bool {
	if !ValidPattern(pattern) || !ValidName(name) {
		return false
	}
	if strings.HasPrefix(pattern, "*.") {
		return strings.HasSuffix(name, pattern[1:])
	}
	return name == pattern
}
