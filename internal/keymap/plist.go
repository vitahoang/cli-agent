package keymap

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"strconv"
)

// parsePlist decodes an XML property list into map[string]any, []any, int,
// float64, string and bool values. Dates and data come back as strings.
func parsePlist(b []byte) (any, error) {
	d := xml.NewDecoder(bytes.NewReader(b))
	d.Strict = false
	for {
		tok, err := d.Token()
		if err != nil {
			return nil, fmt.Errorf("not an XML plist: %w", err)
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "plist" {
			v, _, err := plistNext(d)
			return v, err
		}
	}
}

// plistNext reads the next value, or reports end when the enclosing element
// closes first.
func plistNext(d *xml.Decoder) (v any, end bool, err error) {
	for {
		tok, err := d.Token()
		if err != nil {
			return nil, false, err
		}
		switch t := tok.(type) {
		case xml.EndElement:
			return nil, true, nil
		case xml.StartElement:
			v, err := plistElement(d, t)
			return v, false, err
		}
	}
}

func plistElement(d *xml.Decoder, se xml.StartElement) (any, error) {
	switch se.Name.Local {
	case "dict":
		m := map[string]any{}
		for {
			k, end, err := plistNext(d) // the <key>
			if err != nil {
				return nil, err
			}
			if end {
				return m, nil
			}
			key, ok := k.(string)
			if !ok {
				return nil, fmt.Errorf("plist: dict key is %T", k)
			}
			val, end, err := plistNext(d)
			if err != nil || end {
				return nil, fmt.Errorf("plist: key %q has no value: %v", key, err)
			}
			m[key] = val
		}
	case "array":
		var a []any
		for {
			v, end, err := plistNext(d)
			if err != nil {
				return nil, err
			}
			if end {
				return a, nil
			}
			a = append(a, v)
		}
	case "true":
		return true, d.Skip()
	case "false":
		return false, d.Skip()
	}
	var s string
	if err := d.DecodeElement(&s, &se); err != nil {
		return nil, err
	}
	switch se.Name.Local {
	case "integer":
		return strconv.Atoi(s)
	case "real":
		return strconv.ParseFloat(s, 64)
	}
	return s, nil
}
