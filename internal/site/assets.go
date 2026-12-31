package site

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"unicode"
	"unicode/utf8"

	"ds-panel/internal/access"
)

const (
	MaxAssetBytes     = 2 * 1024 * 1024 // 2 MiB per uploaded site image
	MaxImageDimension = 4096
	MaxImagePixels    = 16 * 1024 * 1024
	maxSVGDepth       = 64
	maxSVGElements    = 10000
	maxSVGUses        = 64
)

var (
	ErrInvalidAsset = access.Problem{Status: http.StatusUnprocessableEntity, Code: "invalid_asset"}
	ErrUnsafeSVG    = access.Problem{Status: http.StatusUnprocessableEntity, Code: "unsafe_svg"}
	ErrAssetTooBig  = access.Problem{Status: http.StatusRequestEntityTooLarge, Code: "asset_too_large"}
	ErrAssetMissing = access.Problem{Status: http.StatusNotFound, Code: "not_found"}
)

var (
	storageKeyPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
	localFragmentRef  = regexp.MustCompile(`^#[A-Za-z_][A-Za-z0-9_.:-]{0,127}$`)
	cssURLPattern     = regexp.MustCompile(`(?i)url\s*\(([^)]*)\)`)
	safeXMLIDPattern  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.:-]{0,127}$`)
)

// ValidatedAsset holds verified (and for SVG, strictly sanitized) image bytes.
type ValidatedAsset struct {
	Data   []byte
	MIME   string
	Digest string
}

// ValidateAndSanitizeAsset validates image bytes strictly by actual file content
// (never trusting extensions or client Content-Type). Allowed formats are PNG,
// JPEG, WebP, and strictly sanitized SVG.
func ValidateAndSanitizeAsset(raw []byte) (ValidatedAsset, error) {
	if len(raw) == 0 {
		return ValidatedAsset{}, ErrInvalidAsset
	}
	if len(raw) > MaxAssetBytes {
		return ValidatedAsset{}, ErrAssetTooBig
	}

	// 1. PNG
	if bytes.HasPrefix(raw, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		if err := validatePNG(raw); err != nil {
			return ValidatedAsset{}, ErrInvalidAsset
		}
		return finalizeAsset(raw, "image/png"), nil
	}

	// 2. JPEG
	if len(raw) >= 3 && raw[0] == 0xff && raw[1] == 0xd8 && raw[2] == 0xff {
		if err := validateJPEG(raw); err != nil {
			return ValidatedAsset{}, ErrInvalidAsset
		}
		return finalizeAsset(raw, "image/jpeg"), nil
	}

	// 3. WebP
	if len(raw) >= 12 && string(raw[:4]) == "RIFF" && string(raw[8:12]) == "WEBP" {
		if err := validateWebP(raw); err != nil {
			return ValidatedAsset{}, ErrInvalidAsset
		}
		return finalizeAsset(raw, "image/webp"), nil
	}

	// 4. SVG (text/XML)
	if looksLikeSVG(raw) {
		clean, err := SanitizeSVG(raw)
		if err != nil {
			return ValidatedAsset{}, err
		}
		if len(clean) == 0 || len(clean) > MaxAssetBytes {
			return ValidatedAsset{}, ErrInvalidAsset
		}
		return finalizeAsset(clean, "image/svg+xml"), nil
	}

	return ValidatedAsset{}, ErrInvalidAsset
}

func finalizeAsset(data []byte, mimeType string) ValidatedAsset {
	sum := sha256.Sum256(data)
	return ValidatedAsset{
		Data:   data,
		MIME:   mimeType,
		Digest: hex.EncodeToString(sum[:]),
	}
}

func validDimensions(w, h int) bool {
	if w <= 0 || h <= 0 || w > MaxImageDimension || h > MaxImageDimension {
		return false
	}
	return int64(w)*int64(h) <= MaxImagePixels
}

func validatePNG(data []byte) error {
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || !validDimensions(cfg.Width, cfg.Height) {
		return ErrInvalidAsset
	}
	if _, err := png.Decode(bytes.NewReader(data)); err != nil {
		return ErrInvalidAsset
	}
	return nil
}

func validateJPEG(data []byte) error {
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || !validDimensions(cfg.Width, cfg.Height) {
		return ErrInvalidAsset
	}
	if _, err := jpeg.Decode(bytes.NewReader(data)); err != nil {
		return ErrInvalidAsset
	}
	return nil
}

// validateWebP validates the RIFF/WEBP container and VP8/VP8L/VP8X bitstream header.
func validateWebP(data []byte) error {
	if len(data) < 20 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		return ErrInvalidAsset
	}
	riffSize := binary.LittleEndian.Uint32(data[4:8])
	if riffSize < 12 || int64(riffSize)+8 != int64(len(data)) {
		return ErrInvalidAsset
	}
	fourCC := string(data[12:16])
	chunkSize := binary.LittleEndian.Uint32(data[16:20])
	payload := data[20:]
	if int64(chunkSize) > int64(len(payload)) {
		return ErrInvalidAsset
	}
	chunk := payload[:chunkSize]

	switch fourCC {
	case "VP8 ":
		// Lossy VP8 frame header: 3-byte frame tag, 3-byte start code 0x9d 0x01 0x2a,
		// 2-byte width (14-bit), 2-byte height (14-bit).
		if int64(chunkSize)+int64(chunkSize%2) != int64(len(payload)) || len(chunk) < 10 {
			return ErrInvalidAsset
		}
		if chunk[0]&1 != 0 { // must be keyframe
			return ErrInvalidAsset
		}
		if chunk[3] != 0x9d || chunk[4] != 0x01 || chunk[5] != 0x2a {
			return ErrInvalidAsset
		}
		w := int(binary.LittleEndian.Uint16(chunk[6:8]) & 0x3fff)
		h := int(binary.LittleEndian.Uint16(chunk[8:10]) & 0x3fff)
		if !validDimensions(w, h) {
			return ErrInvalidAsset
		}
		return nil

	case "VP8L":
		// Lossless VP8L header: signature byte 0x2f, then 4 bytes encoding (w-1, h-1).
		if int64(chunkSize)+int64(chunkSize%2) != int64(len(payload)) || len(chunk) < 5 || chunk[0] != 0x2f {
			return ErrInvalidAsset
		}
		bits := binary.LittleEndian.Uint32(chunk[1:5])
		w := int((bits & 0x3fff) + 1)
		h := int(((bits >> 14) & 0x3fff) + 1)
		if !validDimensions(w, h) {
			return ErrInvalidAsset
		}
		return nil

	case "VP8X":
		// Extended WebP header: 10 bytes (flags + 3 reserved + 24-bit w-1 + 24-bit h-1).
		if len(chunk) != 10 {
			return ErrInvalidAsset
		}
		w := int(uint32(chunk[4])|uint32(chunk[5])<<8|uint32(chunk[6])<<16) + 1
		h := int(uint32(chunk[7])|uint32(chunk[8])<<8|uint32(chunk[9])<<16) + 1
		if !validDimensions(w, h) {
			return ErrInvalidAsset
		}
		// Walk remaining RIFF subchunks to ensure structural validity and presence of image data.
		off := 20 + int(chunkSize)
		if off%2 == 1 {
			off++
		}
		hasImageChunk := false
		for off < len(data) {
			if off+8 > len(data) {
				return ErrInvalidAsset
			}
			subCC := string(data[off : off+4])
			subLen := int(binary.LittleEndian.Uint32(data[off+4 : off+8]))
			off += 8
			if subLen < 0 || off+subLen > len(data) {
				return ErrInvalidAsset
			}
			if subCC == "VP8 " || subCC == "VP8L" || subCC == "ANMF" {
				hasImageChunk = true
			}
			off += subLen
			if off%2 == 1 && off < len(data) {
				off++
			}
		}
		if !hasImageChunk {
			return ErrInvalidAsset
		}
		return nil

	default:
		return ErrInvalidAsset
	}
}

func looksLikeSVG(raw []byte) bool {
	if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) != -1 {
		return false
	}
	trimmed := bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf})
	trimmed = bytes.TrimSpace(trimmed)
	if len(trimmed) < 4 || trimmed[0] != '<' {
		return false
	}
	head := strings.ToLower(string(trimmed[:min(len(trimmed), 256)]))
	if strings.HasPrefix(head, "<svg") || strings.HasPrefix(head, "<?xml") || strings.HasPrefix(head, "<!--") || strings.HasPrefix(head, "<!doctype") {
		return true
	}
	return false
}

// Strict SVG element allowlist.
var svgAllowedElements = map[string]bool{
	"svg":                 true,
	"g":                   true,
	"defs":                true,
	"symbol":              true,
	"use":                 true,
	"title":               true,
	"desc":                true,
	"path":                true,
	"circle":              true,
	"ellipse":             true,
	"rect":                true,
	"line":                true,
	"polyline":            true,
	"polygon":             true,
	"lineargradient":      true,
	"radialgradient":      true,
	"stop":                true,
	"clippath":            true,
	"mask":                true,
	"pattern":             true,
	"filter":              true,
	"feblend":             true,
	"fecolormatrix":       true,
	"fecomponenttransfer": true,
	"fefuncr":             true,
	"fefuncg":             true,
	"fefuncb":             true,
	"fefunca":             true,
	"fecomposite":         true,
	"feconvolvematrix":    true,
	"fediffuselighting":   true,
	"fedisplacementmap":   true,
	"fedropshadow":        true,
	"feflood":             true,
	"fegaussianblur":      true,
	"femerge":             true,
	"femergenode":         true,
	"femorphology":        true,
	"feoffset":            true,
	"fespecularlighting":  true,
	"fetile":              true,
	"feturbulence":        true,
	"fedistantlight":      true,
	"fepointlight":        true,
	"fespotlight":         true,
	"text":                true,
	"tspan":               true,
}

// Canonical camelCase element names for re-serialization.
var svgCanonicalElementName = map[string]string{
	"lineargradient":      "linearGradient",
	"radialgradient":      "radialGradient",
	"clippath":            "clipPath",
	"feblend":             "feBlend",
	"fecolormatrix":       "feColorMatrix",
	"fecomponenttransfer": "feComponentTransfer",
	"fefuncr":             "feFuncR",
	"fefuncg":             "feFuncG",
	"fefuncb":             "feFuncB",
	"fefunca":             "feFuncA",
	"fecomposite":         "feComposite",
	"feconvolvematrix":    "feConvolveMatrix",
	"fediffuselighting":   "feDiffuseLighting",
	"fedisplacementmap":   "feDisplacementMap",
	"fedropshadow":        "feDropShadow",
	"feflood":             "feFlood",
	"fegaussianblur":      "feGaussianBlur",
	"femerge":             "feMerge",
	"femergenode":         "feMergeNode",
	"femorphology":        "feMorphology",
	"feoffset":            "feOffset",
	"fespecularlighting":  "feSpecularLighting",
	"fetile":              "feTile",
	"feturbulence":        "feTurbulence",
	"fedistantlight":      "feDistantLight",
	"fepointlight":        "fePointLight",
	"fespotlight":         "feSpotLight",
}

// Elements that are always rejected as unsafe (422 unsafe_svg).
var svgForbiddenElements = map[string]bool{
	"script":           true,
	"foreignobject":    true,
	"iframe":           true,
	"object":           true,
	"embed":            true,
	"applet":           true,
	"a":                true,
	"image":            true,
	"feimage":          true,
	"handler":          true,
	"listener":         true,
	"animate":          true,
	"animatetransform": true,
	"animatemotion":    true,
	"animatecolor":     true,
	"set":              true,
	"mpath":            true,
	"audio":            true,
	"video":            true,
	"source":           true,
	"form":             true,
	"input":            true,
	"button":           true,
	"textarea":         true,
	"select":           true,
	"meta":             true,
	"link":             true,
	"base":             true,
	"head":             true,
	"body":             true,
	"html":             true,
	"canvas":           true,
}

// Elements whose text content is preserved (escaped via xml.Encoder).
var svgTextElements = map[string]bool{
	"title": true,
	"desc":  true,
	"text":  true,
	"tspan": true,
}

// Elements permitted to carry a local fragment href (#id).
var svgLocalHrefElements = map[string]bool{
	"use":            true,
	"lineargradient": true,
	"radialgradient": true,
	"pattern":        true,
}

// Strict attribute allowlist (lowercase -> canonical SVG attribute name).
var svgAllowedAttrs = map[string]string{
	"id":                          "id",
	"viewbox":                     "viewBox",
	"preserveaspectratio":         "preserveAspectRatio",
	"width":                       "width",
	"height":                      "height",
	"x":                           "x",
	"y":                           "y",
	"x1":                          "x1",
	"y1":                          "y1",
	"x2":                          "x2",
	"y2":                          "y2",
	"cx":                          "cx",
	"cy":                          "cy",
	"r":                           "r",
	"rx":                          "rx",
	"ry":                          "ry",
	"fx":                          "fx",
	"fy":                          "fy",
	"fr":                          "fr",
	"dx":                          "dx",
	"dy":                          "dy",
	"d":                           "d",
	"points":                      "points",
	"transform":                   "transform",
	"gradienttransform":           "gradientTransform",
	"gradientunits":               "gradientUnits",
	"patterntransform":            "patternTransform",
	"patternunits":                "patternUnits",
	"patterncontentunits":         "patternContentUnits",
	"maskunits":                   "maskUnits",
	"maskcontentunits":            "maskContentUnits",
	"clippathunits":               "clipPathUnits",
	"filterunits":                 "filterUnits",
	"primitiveunits":              "primitiveUnits",
	"spreadmethod":                "spreadMethod",
	"offset":                      "offset",
	"fill":                        "fill",
	"fill-opacity":                "fill-opacity",
	"fill-rule":                   "fill-rule",
	"stroke":                      "stroke",
	"stroke-width":                "stroke-width",
	"stroke-linecap":              "stroke-linecap",
	"stroke-linejoin":             "stroke-linejoin",
	"stroke-miterlimit":           "stroke-miterlimit",
	"stroke-dasharray":            "stroke-dasharray",
	"stroke-dashoffset":           "stroke-dashoffset",
	"stroke-opacity":              "stroke-opacity",
	"opacity":                     "opacity",
	"stop-color":                  "stop-color",
	"stop-opacity":                "stop-opacity",
	"color":                       "color",
	"display":                     "display",
	"visibility":                  "visibility",
	"clip-path":                   "clip-path",
	"clip-rule":                   "clip-rule",
	"mask":                        "mask",
	"filter":                      "filter",
	"font-family":                 "font-family",
	"font-size":                   "font-size",
	"font-weight":                 "font-weight",
	"font-style":                  "font-style",
	"text-anchor":                 "text-anchor",
	"dominant-baseline":           "dominant-baseline",
	"letter-spacing":              "letter-spacing",
	"paint-order":                 "paint-order",
	"vector-effect":               "vector-effect",
	"shape-rendering":             "shape-rendering",
	"color-interpolation":         "color-interpolation",
	"color-interpolation-filters": "color-interpolation-filters",
	"stddeviation":                "stdDeviation",
	"in":                          "in",
	"in2":                         "in2",
	"result":                      "result",
	"mode":                        "mode",
	"type":                        "type",
	"values":                      "values",
	"operator":                    "operator",
	"k1":                          "k1",
	"k2":                          "k2",
	"k3":                          "k3",
	"k4":                          "k4",
	"flood-color":                 "flood-color",
	"flood-opacity":               "flood-opacity",
	"radius":                      "radius",
	"scale":                       "scale",
	"basefrequency":               "baseFrequency",
	"numoctaves":                  "numOctaves",
	"seed":                        "seed",
	"stitchtiles":                 "stitchTiles",
	"slope":                       "slope",
	"intercept":                   "intercept",
	"amplitude":                   "amplitude",
	"exponent":                    "exponent",
	"tablevalues":                 "tableValues",
	"azimuth":                     "azimuth",
	"elevation":                   "elevation",
	"role":                        "role",
	"aria-label":                  "aria-label",
	"aria-hidden":                 "aria-hidden",
}

// Inline style properties safely promoted to native SVG presentation attributes.
var svgSafeStyleProps = map[string]string{
	"fill":              "fill",
	"fill-opacity":      "fill-opacity",
	"fill-rule":         "fill-rule",
	"stroke":            "stroke",
	"stroke-width":      "stroke-width",
	"stroke-linecap":    "stroke-linecap",
	"stroke-linejoin":   "stroke-linejoin",
	"stroke-miterlimit": "stroke-miterlimit",
	"stroke-dasharray":  "stroke-dasharray",
	"stroke-dashoffset": "stroke-dashoffset",
	"stroke-opacity":    "stroke-opacity",
	"opacity":           "opacity",
	"stop-color":        "stop-color",
	"stop-opacity":      "stop-opacity",
	"clip-rule":         "clip-rule",
	"clip-path":         "clip-path",
	"mask":              "mask",
	"display":           "display",
	"visibility":        "visibility",
	"color":             "color",
	"paint-order":       "paint-order",
}

// SanitizeSVG parses an SVG document with strict XML rules, rejects malicious
// constructs (scripts, event attributes, foreignObject, external references,
// dangerous CSS, DOCTYPE/entities, SMIL animations), and re-serializes only
// allowlisted SVG elements and attributes.
func SanitizeSVG(raw []byte) ([]byte, error) {
	if len(raw) == 0 || len(raw) > MaxAssetBytes || !utf8.Valid(raw) || bytes.IndexByte(raw, 0) != -1 {
		return nil, ErrInvalidAsset
	}
	trimmed := bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf})
	lowerRaw := strings.ToLower(string(trimmed))
	if strings.Contains(lowerRaw, "<!doctype") || strings.Contains(lowerRaw, "<!entity") {
		return nil, ErrUnsafeSVG
	}

	dec := xml.NewDecoder(bytes.NewReader(trimmed))
	dec.Strict = true
	dec.Entity = nil // Only built-in XML entities (&lt;, &gt;, &amp;, &quot;, &apos;).

	var out bytes.Buffer
	enc := xml.NewEncoder(&out)

	type frame struct {
		local   string
		emitted bool
		isStyle bool
		style   strings.Builder
	}
	var stack []frame
	var sawRoot bool
	var finishedRoot bool
	var elemCount int
	var useCount int

	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, ErrInvalidAsset
		}

		switch t := tok.(type) {
		case xml.Directive:
			// Reject <!DOCTYPE, <!ENTITY, <!ELEMENT, <!ATTLIST, etc.
			return nil, ErrUnsafeSVG

		case xml.ProcInst:
			// Allow only a standard leading <?xml ...?> declaration; reject <?xml-stylesheet?> etc.
			if strings.EqualFold(t.Target, "xml") && !sawRoot {
				continue
			}
			return nil, ErrUnsafeSVG

		case xml.Comment:
			// Strip comments cleanly.
			continue

		case xml.CharData:
			if len(stack) == 0 {
				if len(bytes.TrimSpace(t)) != 0 {
					return nil, ErrInvalidAsset
				}
				continue
			}
			top := &stack[len(stack)-1]
			if top.isStyle {
				top.style.Write(t)
				continue
			}
			if !top.emitted {
				continue
			}
			if svgTextElements[top.local] {
				if err := enc.EncodeToken(xml.CharData(append([]byte(nil), t...))); err != nil {
					return nil, ErrInvalidAsset
				}
			}

		case xml.StartElement:
			if finishedRoot {
				return nil, ErrInvalidAsset
			}
			local := strings.ToLower(strings.TrimSpace(t.Name.Local))
			space := strings.TrimSpace(t.Name.Space)

			// Reject forbidden elements regardless of namespace or depth.
			if svgForbiddenElements[local] {
				return nil, ErrUnsafeSVG
			}
			if space != "" && space != "http://www.w3.org/2000/svg" {
				if isForbiddenNamespace(space) {
					return nil, ErrUnsafeSVG
				}
			}

			if !sawRoot {
				if local != "svg" || (space != "" && space != "http://www.w3.org/2000/svg") {
					return nil, ErrInvalidAsset
				}
				sawRoot = true
			}

			elemCount++
			if elemCount > maxSVGElements || len(stack) >= maxSVGDepth {
				return nil, ErrInvalidAsset
			}

			// Inspect <style> blocks: reject dangerous CSS, strip benign <style>.
			if local == "style" {
				if err := inspectAllAttrs(local, t.Attr); err != nil {
					return nil, err
				}
				stack = append(stack, frame{local: local, emitted: false, isStyle: true})
				continue
			}

			// If already inside a stripped/ignored non-SVG metadata subtree, still check
			// nested elements for forbidden tags and attributes.
			inSkipped := len(stack) > 0 && !stack[len(stack)-1].emitted
			if inSkipped {
				if err := inspectAllAttrs(local, t.Attr); err != nil {
					return nil, err
				}
				stack = append(stack, frame{local: local, emitted: false})
				continue
			}

			// Allowlisted SVG element?
			if !svgAllowedElements[local] || (space != "" && space != "http://www.w3.org/2000/svg") {
				if err := inspectAllAttrs(local, t.Attr); err != nil {
					return nil, err
				}
				stack = append(stack, frame{local: local, emitted: false})
				continue
			}

			if local == "use" {
				useCount++
				if useCount > maxSVGUses {
					return nil, ErrUnsafeSVG
				}
			}

			cleanAttrs, err := sanitizeSVGAttrs(local, t.Attr, len(stack) == 0)
			if err != nil {
				return nil, err
			}

			emitName := local
			if canon, ok := svgCanonicalElementName[local]; ok {
				emitName = canon
			}
			if err := enc.EncodeToken(xml.StartElement{
				Name: xml.Name{Local: emitName},
				Attr: cleanAttrs,
			}); err != nil {
				return nil, ErrInvalidAsset
			}
			stack = append(stack, frame{local: local, emitted: true})

		case xml.EndElement:
			if len(stack) == 0 {
				return nil, ErrInvalidAsset
			}
			top := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if top.isStyle {
				if err := validateBenignCSS(top.style.String()); err != nil {
					return nil, err
				}
			}
			if top.emitted {
				emitName := top.local
				if canon, ok := svgCanonicalElementName[top.local]; ok {
					emitName = canon
				}
				if err := enc.EncodeToken(xml.EndElement{Name: xml.Name{Local: emitName}}); err != nil {
					return nil, ErrInvalidAsset
				}
			}
			if len(stack) == 0 {
				finishedRoot = true
			}
		}
	}

	if !sawRoot || !finishedRoot || len(stack) != 0 {
		return nil, ErrInvalidAsset
	}
	if err := enc.Flush(); err != nil {
		return nil, ErrInvalidAsset
	}
	return out.Bytes(), nil
}

func isForbiddenNamespace(ns string) bool {
	lower := strings.ToLower(strings.TrimSpace(ns))
	return strings.Contains(lower, "xhtml") || strings.Contains(lower, "mathml") || strings.Contains(lower, "javascript")
}

func inspectAllAttrs(elem string, attrs []xml.Attr) error {
	for _, a := range attrs {
		local := strings.ToLower(strings.TrimSpace(a.Name.Local))
		if isEventAttr(local) {
			return ErrUnsafeSVG
		}
		if local == "href" || local == "src" || local == "action" || local == "formaction" || local == "poster" || local == "data" {
			return ErrUnsafeSVG
		}
		if local == "style" {
			if err := validateBenignCSS(a.Value); err != nil {
				return err
			}
		}
		if containsDangerousValue(a.Value) {
			return ErrUnsafeSVG
		}
	}
	_ = elem
	return nil
}

func isEventAttr(local string) bool {
	return len(local) >= 3 && strings.HasPrefix(local, "on")
}

func sanitizeSVGAttrs(elem string, attrs []xml.Attr, isRoot bool) ([]xml.Attr, error) {
	out := make([]xml.Attr, 0, len(attrs)+1)
	seen := make(map[string]bool, len(attrs)+1)
	if isRoot {
		out = append(out, xml.Attr{Name: xml.Name{Local: "xmlns"}, Value: "http://www.w3.org/2000/svg"})
		seen["xmlns"] = true
	}
	var promotedStyle []xml.Attr

	for _, a := range attrs {
		local := strings.ToLower(strings.TrimSpace(a.Name.Local))
		space := strings.TrimSpace(a.Name.Space)

		// Skip XML namespace declarations (handled explicitly on root).
		if local == "xmlns" || space == "xmlns" || strings.EqualFold(space, "http://www.w3.org/2000/xmlns/") {
			lowerNS := compactLower(a.Value)
			if strings.Contains(lowerNS, "javascript:") || strings.Contains(lowerNS, "vbscript:") || strings.Contains(lowerNS, "data:") || isForbiddenNamespace(a.Value) {
				return nil, ErrUnsafeSVG
			}
			continue
		}

		// Always reject any event handler attribute (onload, onerror, onclick, onbegin, ...).
		if isEventAttr(local) {
			return nil, ErrUnsafeSVG
		}

		// Check href / xlink:href strictly.
		if local == "href" {
			if !svgLocalHrefElements[elem] {
				return nil, ErrUnsafeSVG
			}
			val := strings.TrimSpace(a.Value)
			if !localFragmentRef.MatchString(val) {
				return nil, ErrUnsafeSVG
			}
			if !seen["href"] {
				out = append(out, xml.Attr{Name: xml.Name{Local: "href"}, Value: val})
				seen["href"] = true
			}
			continue
		}

		// Reject dangerous reference attributes outright.
		if local == "src" || local == "action" || local == "formaction" || local == "poster" || local == "background" || local == "cite" {
			return nil, ErrUnsafeSVG
		}

		// Inline style: reject dangerous CSS; promote safe presentation properties to SVG attributes.
		if local == "style" {
			props, err := parseSafeInlineStyle(a.Value)
			if err != nil {
				return nil, err
			}
			promotedStyle = append(promotedStyle, props...)
			continue
		}

		// Check any remaining attribute value for dangerous schemes / external url().
		if err := validateAttrValue(local, a.Value); err != nil {
			return nil, err
		}

		// Only emit allowlisted attributes in the default/no namespace.
		if space != "" {
			continue
		}
		canon, ok := svgAllowedAttrs[local]
		if !ok {
			continue
		}
		val := strings.TrimSpace(a.Value)
		if local == "id" && !safeXMLIDPattern.MatchString(val) {
			continue
		}
		if !seen[canon] {
			out = append(out, xml.Attr{Name: xml.Name{Local: canon}, Value: val})
			seen[canon] = true
		}
	}

	for _, a := range promotedStyle {
		if !seen[a.Name.Local] {
			out = append(out, a)
			seen[a.Name.Local] = true
		}
	}
	return out, nil
}

func isStandardXMLNS(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "http://www.w3.org/2000/svg",
		"http://www.w3.org/1999/xlink",
		"http://www.w3.org/xml/1998/namespace",
		"http://www.w3.org/2000/xmlns/",
		"http://www.inkscape.org/namespaces/inkscape",
		"http://sodipodi.sourceforge.net/dtd/sodipodi-0.dtd",
		"http://www.w3.org/1999/02/22-rdf-syntax-ns#",
		"http://creativecommons.org/ns#",
		"http://purl.org/dc/elements/1.1/":
		return true
	default:
		return false
	}
}

func validateAttrValue(local, val string) error {
	if containsDangerousValue(val) {
		return ErrUnsafeSVG
	}
	if strings.Contains(strings.ToLower(val), "url(") || strings.Contains(strings.ToLower(val), "url (") {
		if !allURLsLocalFragment(val) {
			return ErrUnsafeSVG
		}
	}
	_ = local
	return nil
}

func compactLower(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			continue
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

func containsDangerousValue(val string) bool {
	c := compactLower(val)
	for _, bad := range []string{
		"javascript:",
		"vbscript:",
		"data:",
		"http://",
		"https://",
		"file://",
		"ftp://",
		"//",
		"expression(",
		"@import",
		"behavior:",
		"-moz-binding",
	} {
		if strings.Contains(c, bad) {
			return true
		}
	}
	return false
}

func allURLsLocalFragment(val string) bool {
	if strings.ContainsRune(val, '\\') {
		return false
	}
	matches := cssURLPattern.FindAllStringSubmatch(val, -1)
	if len(matches) == 0 {
		return false
	}
	for _, m := range matches {
		inner := strings.TrimSpace(m[1])
		if len(inner) >= 2 && ((inner[0] == '"' && inner[len(inner)-1] == '"') || (inner[0] == '\'' && inner[len(inner)-1] == '\'')) {
			inner = strings.TrimSpace(inner[1 : len(inner)-1])
		}
		if !localFragmentRef.MatchString(inner) {
			return false
		}
	}
	return true
}

func stripCSSComments(css string) (string, bool) {
	var b strings.Builder
	b.Grow(len(css))
	i := 0
	for i < len(css) {
		if i+1 < len(css) && css[i] == '/' && css[i+1] == '*' {
			end := strings.Index(css[i+2:], "*/")
			if end < 0 {
				return "", false
			}
			i += 2 + end + 2
			continue
		}
		b.WriteByte(css[i])
		i++
	}
	return b.String(), true
}

func validateBenignCSS(css string) error {
	if strings.ContainsRune(css, '\\') {
		return ErrUnsafeSVG
	}
	uncommented, ok := stripCSSComments(css)
	if !ok {
		return ErrUnsafeSVG
	}
	c := compactLower(uncommented)
	for _, bad := range []string{
		"@import",
		"@charset",
		"@namespace",
		"url(",
		"expression(",
		"javascript:",
		"vbscript:",
		"data:",
		"behavior:",
		"-moz-binding",
		"http:",
		"https:",
		"//",
		"<",
		">",
	} {
		if strings.Contains(c, bad) {
			return ErrUnsafeSVG
		}
	}
	return nil
}

func parseSafeInlineStyle(style string) ([]xml.Attr, error) {
	if strings.ContainsRune(style, '\\') {
		return nil, ErrUnsafeSVG
	}
	uncommented, ok := stripCSSComments(style)
	if !ok {
		return nil, ErrUnsafeSVG
	}
	c := compactLower(uncommented)
	for _, bad := range []string{
		"@import",
		"expression(",
		"javascript:",
		"vbscript:",
		"data:",
		"behavior:",
		"-moz-binding",
		"http:",
		"https:",
		"//",
		"<",
		">",
	} {
		if strings.Contains(c, bad) {
			return nil, ErrUnsafeSVG
		}
	}
	var out []xml.Attr
	for _, decl := range strings.Split(uncommented, ";") {
		decl = strings.TrimSpace(decl)
		if decl == "" {
			continue
		}
		k, v, ok := strings.Cut(decl, ":")
		if !ok {
			return nil, ErrUnsafeSVG
		}
		prop := strings.ToLower(strings.TrimSpace(k))
		val := strings.TrimSpace(v)
		if strings.Contains(strings.ToLower(val), "url(") || strings.Contains(strings.ToLower(val), "url (") {
			if !allURLsLocalFragment(val) {
				return nil, ErrUnsafeSVG
			}
		}
		canon, allowed := svgSafeStyleProps[prop]
		if !allowed || val == "" || len(val) > 128 {
			continue
		}
		out = append(out, xml.Attr{Name: xml.Name{Local: canon}, Value: val})
	}
	return out, nil
}

// AssetStore manages atomic private on-disk storage for site branding assets
// under <DataDir>/site-assets/ using server-generated random 64-hex keys.
type AssetStore struct {
	DataDir string
	Dir     string
}

func NewAssetStore(dataDir string) AssetStore {
	clean := strings.TrimSpace(dataDir)
	if clean == "" {
		return AssetStore{}
	}
	return AssetStore{
		DataDir: clean,
		Dir:     filepath.Join(clean, "site-assets"),
	}
}

func (s AssetStore) verifyNotSymlinkDir(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return errors.New("asset directory must be a real directory")
	}
	return nil
}

func (s AssetStore) ensureDir() (string, error) {
	if s.DataDir == "" || s.Dir == "" {
		return "", errors.New("asset storage directory is not configured")
	}
	if err := s.verifyNotSymlinkDir(s.DataDir); err != nil {
		return "", err
	}
	if info, err := os.Lstat(s.Dir); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return "", errors.New("site-assets path must be a real directory")
		}
	} else if errors.Is(err, os.ErrNotExist) {
		if err := os.Mkdir(s.Dir, 0700); err != nil {
			return "", err
		}
	} else {
		return "", err
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(s.Dir, 0700); err != nil {
			return "", err
		}
	}
	return filepath.Abs(s.Dir)
}

func (s AssetStore) resolveExistingPath(storageKey string) (string, error) {
	if s.DataDir == "" || s.Dir == "" || !storageKeyPattern.MatchString(storageKey) {
		return "", ErrAssetMissing
	}
	if err := s.verifyNotSymlinkDir(s.DataDir); err != nil {
		return "", ErrAssetMissing
	}
	if err := s.verifyNotSymlinkDir(s.Dir); err != nil {
		return "", ErrAssetMissing
	}
	absDir, err := filepath.Abs(s.Dir)
	if err != nil {
		return "", err
	}
	target := filepath.Join(absDir, storageKey)
	rel, err := filepath.Rel(absDir, target)
	if err != nil || rel != storageKey || !filepath.IsLocal(rel) {
		return "", ErrAssetMissing
	}
	return target, nil
}

// Save writes asset bytes atomically into <DataDir>/site-assets/<64-hex> with mode 0600.
func (s AssetStore) Save(data []byte) (string, error) {
	if len(data) == 0 || len(data) > MaxAssetBytes {
		return "", ErrInvalidAsset
	}
	absDir, err := s.ensureDir()
	if err != nil {
		return "", err
	}
	var rawKey [32]byte
	if _, err := rand.Read(rawKey[:]); err != nil {
		return "", err
	}
	key := hex.EncodeToString(rawKey[:])
	target := filepath.Join(absDir, key)
	rel, err := filepath.Rel(absDir, target)
	if err != nil || rel != key || !filepath.IsLocal(rel) {
		return "", ErrInvalidAsset
	}

	var tmpRand [8]byte
	if _, err := rand.Read(tmpRand[:]); err != nil {
		return "", err
	}
	tmpPath := filepath.Join(absDir, ".tmp-"+hex.EncodeToString(tmpRand[:]))
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return "", err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(tmpPath, 0600); err != nil {
			return "", err
		}
	}
	if err := os.Rename(tmpPath, target); err != nil {
		return "", err
	}
	cleanup = false
	if d, err := os.Open(absDir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return key, nil
}

// Read opens a regular asset file strictly inside <DataDir>/site-assets and
// verifies its SHA-256 digest when expectedDigest is non-empty.
func (s AssetStore) Read(storageKey, expectedDigest string) ([]byte, error) {
	target, err := s.resolveExistingPath(storageKey)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrAssetMissing
		}
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > MaxAssetBytes {
		return nil, ErrAssetMissing
	}
	f, err := os.Open(target)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) || !opened.Mode().IsRegular() {
		return nil, ErrAssetMissing
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxAssetBytes+1))
	if err != nil || len(data) == 0 || len(data) > MaxAssetBytes {
		return nil, ErrAssetMissing
	}
	if expectedDigest != "" {
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != expectedDigest {
			return nil, ErrAssetMissing
		}
	}
	return data, nil
}

// DeleteBestEffort removes a regular asset file strictly inside site-assets.
// It refuses to follow symlinks or traverse outside the directory.
func (s AssetStore) DeleteBestEffort(storageKey string) {
	target, err := s.resolveExistingPath(storageKey)
	if err != nil {
		return
	}
	info, err := os.Lstat(target)
	if err != nil || !info.Mode().IsRegular() {
		return
	}
	_ = os.Remove(target)
}
