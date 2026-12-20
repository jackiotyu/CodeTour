package schema

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// DecodeStrictJSON decodes a single JSON value into dst while rejecting null for structs,
// unknown fields, trailing content, syntax errors, and duplicate or ASCII case-colliding
// object keys at any depth.
func DecodeStrictJSON(data []byte, dst any) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return io.EOF
	}
	if bytes.Equal(trimmed, []byte("null")) && isStructPointer(dst) {
		return errors.New("JSON value must not be null for object target")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return errors.New("unexpected trailing content after JSON object")
	}
	return checkNoDuplicateJSONKeys(data)
}

func isStructPointer(dst any) bool {
	if dst == nil {
		return false
	}
	v := reflect.ValueOf(dst)
	return v.Kind() == reflect.Ptr && v.Elem().Kind() == reflect.Struct
}

// checkNoDuplicateJSONKeys performs a single-pass, zero-reflection scan over data
// rejecting syntax errors, trailing bytes, exact duplicate object keys, and ASCII
// case-insensitive colliding object keys (which Go's encoding/json matches ambiguously).
func checkNoDuplicateJSONKeys(data []byte) error {
	s := jsonScanner{data: data}
	if err := s.scanValue("$"); err != nil {
		return err
	}
	s.skipWS()
	if s.pos < len(s.data) {
		return fmt.Errorf("unexpected trailing JSON token at byte %d", s.pos)
	}
	return nil
}

type jsonScanner struct {
	data []byte
	pos  int
}

func (s *jsonScanner) skipWS() {
	for s.pos < len(s.data) {
		switch s.data[s.pos] {
		case ' ', '\t', '\r', '\n':
			s.pos++
		default:
			return
		}
	}
}

func (s *jsonScanner) scanValue(path string) error {
	s.skipWS()
	if s.pos >= len(s.data) {
		return io.ErrUnexpectedEOF
	}
	switch s.data[s.pos] {
	case '{':
		return s.scanObject(path)
	case '[':
		return s.scanArray(path)
	case '"':
		_, err := s.scanString()
		return err
	case 't':
		return s.expectLiteral("true")
	case 'f':
		return s.expectLiteral("false")
	case 'n':
		return s.expectLiteral("null")
	default:
		return s.scanNumber()
	}
}

func (s *jsonScanner) scanObject(path string) error {
	s.pos++ // '{'
	s.skipWS()
	if s.pos < len(s.data) && s.data[s.pos] == '}' {
		s.pos++
		return nil
	}
	// Small objects avoid map allocations via linear slice check.
	const mapThreshold = 12
	var smallKeys [mapThreshold]string
	var smallFold [mapThreshold]string
	smallN := 0
	var seen map[string]struct{}
	var seenFold map[string]string

	for {
		s.skipWS()
		if s.pos >= len(s.data) || s.data[s.pos] != '"' {
			return fmt.Errorf("expected string key at %s", path)
		}
		key, err := s.scanString()
		if err != nil {
			return err
		}
		fold := asciiLower(key)

		if seen == nil {
			for i := range smallN {
				if smallKeys[i] == key {
					return fmt.Errorf("duplicate JSON key %q at %s", key, path)
				}
				if smallFold[i] == fold {
					return fmt.Errorf("duplicate JSON key %q (case collision) at %s", key, path)
				}
			}
			if smallN < mapThreshold {
				smallKeys[smallN] = key
				smallFold[smallN] = fold
				smallN++
			} else {
				seen = make(map[string]struct{}, smallN+8)
				seenFold = make(map[string]string, smallN+8)
				for i := range smallN {
					seen[smallKeys[i]] = struct{}{}
					seenFold[smallFold[i]] = smallKeys[i]
				}
				if _, dup := seen[key]; dup {
					return fmt.Errorf("duplicate JSON key %q at %s", key, path)
				}
				if _, dup := seenFold[fold]; dup {
					return fmt.Errorf("duplicate JSON key %q (case collision) at %s", key, path)
				}
				seen[key] = struct{}{}
				seenFold[fold] = key
			}
		} else {
			if _, dup := seen[key]; dup {
				return fmt.Errorf("duplicate JSON key %q at %s", key, path)
			}
			if _, dup := seenFold[fold]; dup {
				return fmt.Errorf("duplicate JSON key %q (case collision) at %s", key, path)
			}
			seen[key] = struct{}{}
			seenFold[fold] = key
		}

		s.skipWS()
		if s.pos >= len(s.data) || s.data[s.pos] != ':' {
			return fmt.Errorf("expected ':' at %s.%s", path, key)
		}
		s.pos++
		if err := s.scanValue(path + "." + key); err != nil {
			return err
		}
		s.skipWS()
		if s.pos >= len(s.data) {
			return io.ErrUnexpectedEOF
		}
		if s.data[s.pos] == '}' {
			s.pos++
			return nil
		}
		if s.data[s.pos] != ',' {
			return fmt.Errorf("expected ',' or '}' at %s", path)
		}
		s.pos++
	}
}

func (s *jsonScanner) scanArray(path string) error {
	s.pos++ // '['
	s.skipWS()
	if s.pos < len(s.data) && s.data[s.pos] == ']' {
		s.pos++
		return nil
	}
	for idx := 0; ; idx++ {
		if err := s.scanValue(fmt.Sprintf("%s[%d]", path, idx)); err != nil {
			return err
		}
		s.skipWS()
		if s.pos >= len(s.data) {
			return io.ErrUnexpectedEOF
		}
		if s.data[s.pos] == ']' {
			s.pos++
			return nil
		}
		if s.data[s.pos] != ',' {
			return fmt.Errorf("expected ',' or ']' at %s", path)
		}
		s.pos++
	}
}

func (s *jsonScanner) scanString() (string, error) {
	s.pos++ // opening '"'
	start := s.pos
	hasEscape := false
	for s.pos < len(s.data) {
		c := s.data[s.pos]
		if c == '"' {
			raw := s.data[start:s.pos]
			s.pos++
			if !hasEscape {
				return string(raw), nil
			}
			return unescapeJSONString(raw)
		}
		if c == '\\' {
			hasEscape = true
			s.pos += 2
			continue
		}
		if c < 0x20 {
			return "", fmt.Errorf("invalid control character in JSON string at byte %d", s.pos)
		}
		s.pos++
	}
	return "", io.ErrUnexpectedEOF
}

func unescapeJSONString(raw []byte) (string, error) {
	var b strings.Builder
	b.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c != '\\' {
			b.WriteByte(c)
			continue
		}
		i++
		if i >= len(raw) {
			return "", io.ErrUnexpectedEOF
		}
		switch raw[i] {
		case '"', '\\', '/':
			b.WriteByte(raw[i])
		case 'b':
			b.WriteByte('\b')
		case 'f':
			b.WriteByte('\f')
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 't':
			b.WriteByte('\t')
		case 'u':
			if i+4 >= len(raw) {
				return "", io.ErrUnexpectedEOF
			}
			r1, err := strconv.ParseUint(string(raw[i+1:i+5]), 16, 16)
			if err != nil {
				return "", fmt.Errorf("invalid \\u escape: %w", err)
			}
			i += 4
			ru := rune(r1)
			if utf16.IsSurrogate(ru) && i+6 < len(raw) && raw[i+1] == '\\' && raw[i+2] == 'u' {
				if r2, err := strconv.ParseUint(string(raw[i+3:i+7]), 16, 16); err == nil {
					ru = utf16.DecodeRune(ru, rune(r2))
					i += 6
				}
			}
			b.WriteRune(ru)
		default:
			return "", fmt.Errorf("invalid escape sequence \\%c", raw[i])
		}
	}
	return b.String(), nil
}

func (s *jsonScanner) expectLiteral(lit string) error {
	if s.pos+len(lit) > len(s.data) || string(s.data[s.pos:s.pos+len(lit)]) != lit {
		return fmt.Errorf("invalid JSON literal at byte %d", s.pos)
	}
	s.pos += len(lit)
	return nil
}

func (s *jsonScanner) scanNumber() error {
	start := s.pos
	if s.data[s.pos] == '-' {
		s.pos++
	}
	if s.pos >= len(s.data) {
		return io.ErrUnexpectedEOF
	}
	if s.data[s.pos] == '0' {
		s.pos++
	} else if s.data[s.pos] >= '1' && s.data[s.pos] <= '9' {
		for s.pos < len(s.data) && s.data[s.pos] >= '0' && s.data[s.pos] <= '9' {
			s.pos++
		}
	} else {
		return fmt.Errorf("invalid JSON number at byte %d", start)
	}
	if s.pos < len(s.data) && s.data[s.pos] == '.' {
		s.pos++
		if s.pos >= len(s.data) || s.data[s.pos] < '0' || s.data[s.pos] > '9' {
			return fmt.Errorf("invalid JSON fraction at byte %d", s.pos)
		}
		for s.pos < len(s.data) && s.data[s.pos] >= '0' && s.data[s.pos] <= '9' {
			s.pos++
		}
	}
	if s.pos < len(s.data) && (s.data[s.pos] == 'e' || s.data[s.pos] == 'E') {
		s.pos++
		if s.pos < len(s.data) && (s.data[s.pos] == '+' || s.data[s.pos] == '-') {
			s.pos++
		}
		if s.pos >= len(s.data) || s.data[s.pos] < '0' || s.data[s.pos] > '9' {
			return fmt.Errorf("invalid JSON exponent at byte %d", s.pos)
		}
		for s.pos < len(s.data) && s.data[s.pos] >= '0' && s.data[s.pos] <= '9' {
			s.pos++
		}
	}
	return nil
}

func asciiLower(s string) string {
	hasUpper := false
	for i := range len(s) {
		if s[i] >= 'A' && s[i] <= 'Z' {
			hasUpper = true
			break
		}
	}
	if !hasUpper {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := range len(s) {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		b.WriteByte(c)
	}
	if !utf8.ValidString(s) {
		return s
	}
	return b.String()
}
