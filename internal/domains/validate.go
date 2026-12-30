package domains

import (
	"errors"
	"math"
	"net/netip"
	"strings"
	"unicode"
	"unicode/utf8"
)

var ErrInvalidDomain = errors.New("invalid domain")

const (
	punyBase        int32 = 36
	punyTMin        int32 = 1
	punyTMax        int32 = 26
	punySkew        int32 = 38
	punyDamp        int32 = 700
	punyInitialBias int32 = 72
	punyInitialN    int32 = 128
)

// NormalizeHost validates a domain name and returns its normalized lowercase
// ASCII (punycode for IDN labels) form and Unicode display form.
func NormalizeHost(raw string) (asciiHost string, displayHost string, err error) {
	if !utf8.ValidString(raw) {
		return "", "", ErrInvalidDomain
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", ErrInvalidDomain
	}
	// Reject any control chars, whitespace, schemes, ports, paths, wildcards, brackets, etc.
	for _, r := range s {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return "", "", ErrInvalidDomain
		}
		switch r {
		case ':', '/', '\\', '?', '#', '@', '*', '[', ']', '%', '!', '$', '&', '\'', '(', ')', '+', ',', ';', '=', '_', '"', '<', '>', '`', '{', '|', '}', '~', '^':
			return "", "", ErrInvalidDomain
		}
	}
	// Normalize IDNA label separators to ASCII dot.
	s = strings.Map(func(r rune) rune {
		switch r {
		case '\u3002', '\uFF0E', '\uFF61':
			return '.'
		default:
			return r
		}
	}, s)

	// Strip at most a single trailing dot.
	s = strings.TrimSuffix(s, ".")
	if s == "" || strings.HasPrefix(s, ".") || strings.HasSuffix(s, ".") {
		return "", "", ErrInvalidDomain
	}

	// Reject raw IP addresses (IPv4 or IPv6).
	if _, err := netip.ParseAddr(s); err == nil {
		return "", "", ErrInvalidDomain
	}

	labels := strings.Split(s, ".")
	if len(labels) < 2 {
		return "", "", ErrInvalidDomain
	}

	asciiLabels := make([]string, len(labels))
	displayLabels := make([]string, len(labels))

	for i, rawLabel := range labels {
		if rawLabel == "" {
			return "", "", ErrInvalidDomain
		}
		lower := strings.ToLower(rawLabel)
		hasNonASCII := false
		for _, r := range lower {
			if r >= 0x80 {
				hasNonASCII = true
				if !isAllowedIDNRune(r) {
					return "", "", ErrInvalidDomain
				}
			} else if !isAllowedASCIIRune(r) {
				return "", "", ErrInvalidDomain
			}
		}

		var aLabel, dLabel string
		if hasNonASCII {
			if strings.HasPrefix(lower, "-") || strings.HasSuffix(lower, "-") {
				return "", "", ErrInvalidDomain
			}
			encoded, err := punycodeEncode(lower)
			if err != nil {
				return "", "", ErrInvalidDomain
			}
			aLabel = "xn--" + encoded
			dLabel = lower
		} else {
			aLabel = lower
			if strings.HasPrefix(aLabel, "xn--") {
				payload := aLabel[4:]
				if payload == "" {
					return "", "", ErrInvalidDomain
				}
				decoded, err := punycodeDecode(payload)
				if err != nil || decoded == "" {
					return "", "", ErrInvalidDomain
				}
				decodedHasNonASCII := false
				for _, r := range decoded {
					if r >= 0x80 {
						decodedHasNonASCII = true
						if !isAllowedIDNRune(r) {
							return "", "", ErrInvalidDomain
						}
					} else if !isAllowedASCIIRune(r) {
						return "", "", ErrInvalidDomain
					}
				}
				if !decodedHasNonASCII || strings.HasPrefix(decoded, "-") || strings.HasSuffix(decoded, "-") {
					return "", "", ErrInvalidDomain
				}
				// Verify canonical round-trip.
				reencoded, err := punycodeEncode(strings.ToLower(decoded))
				if err != nil || "xn--"+reencoded != aLabel {
					return "", "", ErrInvalidDomain
				}
				dLabel = strings.ToLower(decoded)
			} else {
				// Disallow reserved RFC 5891 hyphen positions (-- at 2..3) for non-xn-- labels.
				if len(aLabel) >= 4 && aLabel[2] == '-' && aLabel[3] == '-' {
					return "", "", ErrInvalidDomain
				}
				dLabel = aLabel
			}
		}

		if !validASCIILabel(aLabel) {
			return "", "", ErrInvalidDomain
		}
		asciiLabels[i] = aLabel
		displayLabels[i] = dLabel
	}

	// TLD checks: at least 2 ASCII chars and not all digits (rejects numeric IPv4-like names).
	tld := asciiLabels[len(asciiLabels)-1]
	if len(tld) < 2 || isAllDigits(tld) {
		return "", "", ErrInvalidDomain
	}

	asciiHost = strings.Join(asciiLabels, ".")
	displayHost = strings.Join(displayLabels, ".")

	if len(asciiHost) > 253 {
		return "", "", ErrInvalidDomain
	}
	if _, err := netip.ParseAddr(asciiHost); err == nil {
		return "", "", ErrInvalidDomain
	}
	if asciiHost == "localhost" || strings.HasSuffix(asciiHost, ".localhost") || strings.HasSuffix(asciiHost, ".local") {
		return "", "", ErrInvalidDomain
	}
	return asciiHost, displayHost, nil
}

func isAllowedASCIIRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-'
}

func isAllowedIDNRune(r rune) bool {
	if r == unicode.ReplacementChar || unicode.IsControl(r) || unicode.IsSpace(r) {
		return false
	}
	return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r)
}

func validASCIILabel(label string) bool {
	if len(label) == 0 || len(label) > 63 {
		return false
	}
	if label[0] == '-' || label[len(label)-1] == '-' {
		return false
	}
	for i := 0; i < len(label); i++ {
		c := label[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
			return false
		}
	}
	return true
}

func isAllDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}

func punyAdapt(delta, numPoints int32, firstTime bool) int32 {
	if firstTime {
		delta /= punyDamp
	} else {
		delta /= 2
	}
	delta += delta / numPoints
	var k int32
	for delta > ((punyBase-punyTMin)*punyTMax)/2 {
		delta /= punyBase - punyTMin
		k += punyBase
	}
	return k + ((punyBase-punyTMin+1)*delta)/(delta+punySkew)
}

func encodeDigit(d int32) byte {
	if d < 26 {
		return byte('a' + d)
	}
	return byte('0' + (d - 26))
}

func decodeDigit(b byte) (int32, bool) {
	switch {
	case b >= 'a' && b <= 'z':
		return int32(b - 'a'), true
	case b >= 'A' && b <= 'Z':
		return int32(b - 'A'), true
	case b >= '0' && b <= '9':
		return int32(b-'0') + 26, true
	default:
		return 0, false
	}
}

func punycodeEncode(s string) (string, error) {
	runes := []rune(s)
	out := make([]byte, 0, len(s)*2)
	for _, r := range runes {
		if r < 0x80 {
			out = append(out, byte(r))
		}
	}
	b := int32(len(out))
	h := b
	if b > 0 {
		out = append(out, '-')
	}
	n := punyInitialN
	var delta int32
	bias := punyInitialBias

	for h < int32(len(runes)) {
		m := int32(math.MaxInt32)
		for _, r := range runes {
			if r >= n && r < m {
				m = r
			}
		}
		if m == math.MaxInt32 {
			return "", ErrInvalidDomain
		}
		if m-n > (math.MaxInt32-delta)/(h+1) {
			return "", ErrInvalidDomain
		}
		delta += (m - n) * (h + 1)
		n = m

		for _, r := range runes {
			if r < n {
				if delta == math.MaxInt32 {
					return "", ErrInvalidDomain
				}
				delta++
			} else if r == n {
				q := delta
				for k := punyBase; ; k += punyBase {
					t := k - bias
					if t < punyTMin {
						t = punyTMin
					} else if t > punyTMax {
						t = punyTMax
					}
					if q < t {
						break
					}
					out = append(out, encodeDigit(t+(q-t)%(punyBase-t)))
					q = (q - t) / (punyBase - t)
				}
				out = append(out, encodeDigit(q))
				bias = punyAdapt(delta, h+1, h == b)
				delta = 0
				h++
			}
		}
		delta++
		n++
	}
	return string(out), nil
}

func punycodeDecode(encoded string) (string, error) {
	if encoded == "" {
		return "", ErrInvalidDomain
	}
	delim := strings.LastIndexByte(encoded, '-')
	out := make([]rune, 0, len(encoded))
	pos := 0
	if delim >= 0 {
		for j := 0; j < delim; j++ {
			if encoded[j] >= 0x80 {
				return "", ErrInvalidDomain
			}
			out = append(out, rune(encoded[j]))
		}
		pos = delim + 1
	}

	n := punyInitialN
	var i int32
	bias := punyInitialBias

	for pos < len(encoded) {
		oldi := i
		var w int32 = 1
		for k := punyBase; ; k += punyBase {
			if pos >= len(encoded) {
				return "", ErrInvalidDomain
			}
			digit, ok := decodeDigit(encoded[pos])
			pos++
			if !ok {
				return "", ErrInvalidDomain
			}
			if digit > (math.MaxInt32-i)/w {
				return "", ErrInvalidDomain
			}
			i += digit * w
			t := k - bias
			if t < punyTMin {
				t = punyTMin
			} else if t > punyTMax {
				t = punyTMax
			}
			if digit < t {
				break
			}
			if w > math.MaxInt32/(punyBase-t) {
				return "", ErrInvalidDomain
			}
			w *= punyBase - t
		}
		outLen := int32(len(out) + 1)
		bias = punyAdapt(i-oldi, outLen, oldi == 0)
		if i/outLen > math.MaxInt32-n {
			return "", ErrInvalidDomain
		}
		n += i / outLen
		i %= outLen
		if n > unicode.MaxRune || !utf8.ValidRune(n) {
			return "", ErrInvalidDomain
		}
		out = append(out, 0)
		copy(out[i+1:], out[i:])
		out[i] = n
		i++
	}
	return string(out), nil
}
