package extensions

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

type SecretMeta struct {
	SecretID  string `json:"secretId"`
	RotatedAt string `json:"rotatedAt"`
}

type FieldDiff struct {
	Field   string `json:"field"`
	Secret  bool   `json:"secret,omitempty"`
	Changed bool   `json:"changed"`
	Current any    `json:"current,omitempty"`
	Next    any    `json:"next,omitempty"`
}

var allowedSchemaKeywords = map[string]bool{
	"$schema": true, "$defs": true, "definitions": true, "$ref": true,
	"title": true, "description": true, "type": true, "properties": true,
	"required": true, "additionalProperties": true, "enum": true, "const": true,
	"minLength": true, "maxLength": true, "pattern": true,
	"minimum": true, "maximum": true, "default": true,
	"dependentRequired": true, "if": true, "then": true, "else": true,
	"x-ui": true, "x-secret": true,
}

// ValidateSettingsSchema verifies that raw is a strict JSON Schema 2020-12
// restricted subset object with root type=object, additionalProperties=false,
// no duplicate keys and no remote $ref targets.
func ValidateSettingsSchema(raw []byte) (map[string]any, error) {
	if err := CheckStrictJSON(raw); err != nil {
		return nil, fmt.Errorf("invalid schema JSON: %w", err)
	}
	var root map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&root); err != nil {
		return nil, fmt.Errorf("schema must be a JSON object: %w", err)
	}
	if root["type"] != "object" {
		return nil, errors.New("settings schema root type must be object")
	}
	if addl, ok := root["additionalProperties"].(bool); !ok || addl {
		return nil, errors.New("settings schema root must set additionalProperties=false")
	}
	if err := validateSchemaNode(root, root, 0); err != nil {
		return nil, err
	}
	return root, nil
}

func validateSchemaNode(root, node map[string]any, depth int) error {
	if depth > 12 {
		return errors.New("schema depth limit exceeded")
	}
	for k, v := range node {
		if !allowedSchemaKeywords[k] {
			return fmt.Errorf("unsupported schema keyword: %s", k)
		}
		if k == "$ref" {
			ref, ok := v.(string)
			if !ok || (!strings.HasPrefix(ref, "#/$defs/") && !strings.HasPrefix(ref, "#/definitions/")) {
				return fmt.Errorf("remote or unsupported $ref forbidden: %v", v)
			}
			if _, err := resolveLocalRef(root, ref); err != nil {
				return err
			}
		}
		if k == "pattern" {
			pat, ok := v.(string)
			if !ok {
				return errors.New("pattern must be string")
			}
			if _, err := regexp.Compile(pat); err != nil {
				return fmt.Errorf("invalid pattern: %w", err)
			}
		}
		if k == "properties" || k == "$defs" || k == "definitions" {
			m, ok := v.(map[string]any)
			if !ok {
				return fmt.Errorf("%s must be object", k)
			}
			for _, child := range m {
				cm, ok := child.(map[string]any)
				if !ok {
					return fmt.Errorf("%s entries must be objects", k)
				}
				if err := validateSchemaNode(root, cm, depth+1); err != nil {
					return err
				}
			}
		}
		if k == "if" || k == "then" || k == "else" {
			cm, ok := v.(map[string]any)
			if !ok {
				return fmt.Errorf("%s must be object", k)
			}
			if err := validateSchemaNode(root, cm, depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}

func resolveLocalRef(root map[string]any, ref string) (map[string]any, error) {
	parts := strings.Split(strings.TrimPrefix(ref, "#/"), "/")
	var cur any = root
	for _, p := range parts {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("unresolved local $ref: %s", ref)
		}
		next, exists := m[p]
		if !exists {
			return nil, fmt.Errorf("unresolved local $ref: %s", ref)
		}
		cur = next
	}
	out, ok := cur.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("local $ref target is not an object: %s", ref)
	}
	return out, nil
}

func effectivePropSchema(root, prop map[string]any) (map[string]any, error) {
	if ref, ok := prop["$ref"].(string); ok {
		resolved, err := resolveLocalRef(root, ref)
		if err != nil {
			return nil, err
		}
		merged := make(map[string]any, len(resolved)+len(prop))
		for k, v := range resolved {
			merged[k] = v
		}
		for k, v := range prop {
			if k != "$ref" {
				merged[k] = v
			}
		}
		return merged, nil
	}
	return prop, nil
}

func IsSecretField(root, prop map[string]any) bool {
	p, err := effectivePropSchema(root, prop)
	if err != nil {
		return false
	}
	b, _ := p["x-secret"].(bool)
	return b
}

func WidgetOf(root, prop map[string]any) string {
	p, err := effectivePropSchema(root, prop)
	if err != nil {
		return ""
	}
	ui, _ := p["x-ui"].(map[string]any)
	w, _ := ui["widget"].(string)
	return w
}

// ValidateSettingsValues performs authoritative server-side validation of
// plugin settings against the restricted JSON Schema 2020-12 subset, separating
// x-secret plaintext from stored non-secret values.
func ValidateSettingsValues(
	schema map[string]any,
	incoming map[string]any,
	existingSecrets map[string]SecretMeta,
	allowedEndpoints map[string]bool,
) (cleanValues map[string]any, newSecrets map[string]string, keptSecrets map[string]SecretMeta, err error) {
	props, _ := schema["properties"].(map[string]any)
	if incoming == nil {
		incoming = map[string]any{}
	}
	cleanValues = map[string]any{}
	newSecrets = map[string]string{}
	keptSecrets = map[string]SecretMeta{}

	// Reject undeclared fields (additionalProperties: false).
	for k := range incoming {
		if _, ok := props[k]; !ok {
			return nil, nil, nil, fmt.Errorf("unexpected setting field: %s", k)
		}
	}

	// Validate each declared field and apply defaults for omitted non-secret fields.
	for name, rawProp := range props {
		propMap, _ := rawProp.(map[string]any)
		prop, err := effectivePropSchema(schema, propMap)
		if err != nil {
			return nil, nil, nil, err
		}
		isSecret, _ := prop["x-secret"].(bool)
		val, present := incoming[name]

		if isSecret {
			strVal, isStr := val.(string)
			if !present || val == nil || (isStr && strVal == "") {
				if meta, ok := existingSecrets[name]; ok && meta.SecretID != "" {
					keptSecrets[name] = meta
				}
				continue
			}
			if !isStr {
				return nil, nil, nil, fmt.Errorf("secret field %s must be a string", name)
			}
			if err := checkScalarConstraints(name, strVal, prop); err != nil {
				return nil, nil, nil, err
			}
			newSecrets[name] = strVal
			continue
		}

		if !present || val == nil {
			if def, hasDef := prop["default"]; hasDef {
				val = normalizeJSONVal(def)
				present = true
			} else {
				continue
			}
		} else {
			val = normalizeJSONVal(val)
		}
		if err := checkScalarConstraints(name, val, prop); err != nil {
			return nil, nil, nil, err
		}
		if WidgetOf(schema, prop) == "authorized-endpoint" {
			ep, _ := val.(string)
			if allowedEndpoints != nil && !allowedEndpoints[ep] {
				return nil, nil, nil, fmt.Errorf("endpoint %q is not an authorized target", ep)
			}
		}
		cleanValues[name] = val
	}

	// Build presence map (including kept/new secrets as non-empty strings for required/if checks).
	effective := make(map[string]any, len(cleanValues)+len(newSecrets)+len(keptSecrets))
	for k, v := range cleanValues {
		effective[k] = v
	}
	for k := range newSecrets {
		effective[k] = "<configured>"
	}
	for k := range keptSecrets {
		effective[k] = "<configured>"
	}

	if err := checkObjectRules(schema, effective); err != nil {
		return nil, nil, nil, err
	}
	return cleanValues, newSecrets, keptSecrets, nil
}

func checkObjectRules(rule map[string]any, obj map[string]any) error {
	if reqs, ok := rule["required"].([]any); ok {
		for _, r := range reqs {
			name, _ := r.(string)
			if _, present := obj[name]; !present {
				return fmt.Errorf("missing required setting: %s", name)
			}
		}
	}
	if depReq, ok := rule["dependentRequired"].(map[string]any); ok {
		for trigger, rawDeps := range depReq {
			if _, present := obj[trigger]; !present {
				continue
			}
			deps, _ := rawDeps.([]any)
			for _, d := range deps {
				depName, _ := d.(string)
				if _, ok := obj[depName]; !ok {
					return fmt.Errorf("setting %s requires %s", trigger, depName)
				}
			}
		}
	}
	if ifNode, ok := rule["if"].(map[string]any); ok {
		if matchesCondition(ifNode, obj) {
			if thenNode, ok := rule["then"].(map[string]any); ok {
				if err := checkObjectRules(thenNode, obj); err != nil {
					return err
				}
			}
		} else if elseNode, ok := rule["else"].(map[string]any); ok {
			if err := checkObjectRules(elseNode, obj); err != nil {
				return err
			}
		}
	}
	return nil
}

func matchesCondition(cond map[string]any, obj map[string]any) bool {
	if reqs, ok := cond["required"].([]any); ok {
		for _, r := range reqs {
			if _, exists := obj[fmt.Sprint(r)]; !exists {
				return false
			}
		}
	}
	if props, ok := cond["properties"].(map[string]any); ok {
		for k, rawSub := range props {
			val, exists := obj[k]
			if !exists {
				return false
			}
			sub, _ := rawSub.(map[string]any)
			if c, hasConst := sub["const"]; hasConst {
				if !reflect.DeepEqual(normalizeJSONVal(val), normalizeJSONVal(c)) {
					return false
				}
			}
			if enumRaw, hasEnum := sub["enum"].([]any); hasEnum {
				found := false
				for _, e := range enumRaw {
					if reflect.DeepEqual(normalizeJSONVal(val), normalizeJSONVal(e)) {
						found = true
						break
					}
				}
				if !found {
					return false
				}
			}
		}
	}
	return true
}

func normalizeJSONVal(v any) any {
	if n, ok := v.(json.Number); ok {
		if i, err := n.Int64(); err == nil {
			return i
		}
		if f, err := n.Float64(); err == nil {
			return f
		}
	}
	if f, ok := v.(float64); ok && math.Trunc(f) == f && f >= math.MinInt64 && f <= math.MaxInt64 {
		return int64(f)
	}
	return v
}

func asInt64(v any) (int64, bool) {
	switch x := normalizeJSONVal(v).(type) {
	case int64:
		return x, true
	case int:
		return int64(x), true
	default:
		return 0, false
	}
}

func checkScalarConstraints(field string, val any, prop map[string]any) error {
	if typ, ok := prop["type"].(string); ok {
		switch typ {
		case "string":
			s, ok := val.(string)
			if !ok {
				return fmt.Errorf("field %s must be string", field)
			}
			n := int64(utf8.RuneCountInString(s))
			if minL, ok := asInt64(prop["minLength"]); ok && n < minL {
				return fmt.Errorf("field %s shorter than minLength %d", field, minL)
			}
			if maxL, ok := asInt64(prop["maxLength"]); ok && n > maxL {
				return fmt.Errorf("field %s exceeds maxLength %d", field, maxL)
			}
			if pat, ok := prop["pattern"].(string); ok {
				if !regexp.MustCompile(pat).MatchString(s) {
					return fmt.Errorf("field %s does not match pattern", field)
				}
			}
		case "integer":
			i, ok := asInt64(val)
			if !ok {
				return fmt.Errorf("field %s must be integer", field)
			}
			if minV, ok := asInt64(prop["minimum"]); ok && i < minV {
				return fmt.Errorf("field %s below minimum %d", field, minV)
			}
			if maxV, ok := asInt64(prop["maximum"]); ok && i > maxV {
				return fmt.Errorf("field %s exceeds maximum %d", field, maxV)
			}
		case "boolean":
			if _, ok := val.(bool); !ok {
				return fmt.Errorf("field %s must be boolean", field)
			}
		default:
			return fmt.Errorf("unsupported type %s for field %s", typ, field)
		}
	}
	if c, hasConst := prop["const"]; hasConst {
		if !reflect.DeepEqual(normalizeJSONVal(val), normalizeJSONVal(c)) {
			return fmt.Errorf("field %s must equal constant value", field)
		}
	}
	if enumRaw, ok := prop["enum"].([]any); ok {
		matched := false
		for _, item := range enumRaw {
			if reflect.DeepEqual(normalizeJSONVal(val), normalizeJSONVal(item)) {
				matched = true
				break
			}
		}
		if !matched {
			return fmt.Errorf("field %s value not in allowed enum", field)
		}
	}
	return nil
}

// DiffSettings computes conflict differences between current saved settings
// and incoming values. Secret fields never disclose plaintext.
func DiffSettings(schema map[string]any, currentVals, incomingVals map[string]any, newSecrets map[string]string) []FieldDiff {
	props, _ := schema["properties"].(map[string]any)
	keys := make([]string, 0, len(props))
	for k := range props {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	diffs := []FieldDiff{}
	for _, k := range keys {
		propMap, _ := props[k].(map[string]any)
		if IsSecretField(schema, propMap) {
			if _, changed := newSecrets[k]; changed {
				diffs = append(diffs, FieldDiff{Field: k, Secret: true, Changed: true})
			}
			continue
		}
		cur := normalizeJSONVal(currentVals[k])
		nxt := normalizeJSONVal(incomingVals[k])
		if !reflect.DeepEqual(cur, nxt) {
			diffs = append(diffs, FieldDiff{Field: k, Changed: true, Current: cur, Next: nxt})
		}
	}
	return diffs
}
