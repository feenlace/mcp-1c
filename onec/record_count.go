package onec

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"regexp"
	"strings"
	"time"
	"unicode"
)

// CountPeriod is a half-open civil-time interval in the selected base, without a timezone.
type CountPeriod struct {
	Field string `json:"field"`
	Start string `json:"start"`
	End   string `json:"end"`
}
type CountReference struct {
	CatalogName string `json:"catalog_name"`
	UUID        string `json:"uuid"`
}
type CountOrganization struct {
	Field     string         `json:"field"`
	Reference CountReference `json:"reference"`
}
type RecordCountRequest struct {
	ObjectType   string             `json:"object_type"`
	ObjectName   string             `json:"object_name"`
	Period       *CountPeriod       `json:"period,omitempty"`
	Organization *CountOrganization `json:"organization,omitempty"`
}
type RecordCountResult struct {
	ObjectType   string             `json:"object_type"`
	ObjectName   string             `json:"object_name"`
	Count        int64              `json:"count"`
	Period       *CountPeriod       `json:"period,omitempty"`
	Organization *CountOrganization `json:"organization,omitempty"`
}

var countUUID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func countIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if r != '_' && !unicode.IsLetter(r) && (i == 0 || !unicode.IsDigit(r)) {
			return false
		}
	}
	return true
}

// ValidReferenceIdentity checks the name and nonempty UUID shared by typed query and count references.
func ValidReferenceIdentity(name, uuid string) bool {
	return countIdentifier(name) && countUUID.MatchString(uuid) && !strings.EqualFold(uuid, "00000000-0000-0000-0000-000000000000")
}

func validateCountRequest(r RecordCountRequest) error {
	if r.ObjectType != "Catalog" && r.ObjectType != "Document" {
		return fmt.Errorf("В object_type укажите Catalog для справочника или Document для документа.")
	}
	if !countIdentifier(r.ObjectName) {
		return fmt.Errorf("В object_name укажите техническое имя без префикса вида, например Товары. Допускаются буквы, цифры и знак подчёркивания. Первый символ не может быть цифрой.")
	}
	if p := r.Period; p != nil {
		if !countIdentifier(p.Field) {
			return fmt.Errorf("В period.field укажите техническое имя поля даты, например Дата.")
		}
		for _, date := range []struct{ field, value string }{{"period.start", p.Start}, {"period.end", p.End}} {
			t, err := time.Parse("2006-01-02T15:04:05", date.value)
			if err != nil || len(date.value) != 19 || t.Year() < 1 || t.Format("2006-01-02T15:04:05") != date.value {
				return fmt.Errorf("В %s укажите существующую дату со временем в формате YYYY-MM-DDTHH:MM:SS без часового пояса.", date.field)
			}
		}
		if p.Start >= p.End {
			return fmt.Errorf("Значение period.start должно быть раньше period.end. Правая граница в период не входит.")
		}
	}
	if o := r.Organization; o != nil {
		if !countIdentifier(o.Field) || !ValidReferenceIdentity(o.Reference.CatalogName, o.Reference.UUID) {
			return fmt.Errorf("В organization.field укажите техническое имя поля организации, в organization.reference.catalog_name укажите техническое имя справочника, а в organization.reference.uuid передайте ненулевой UUID элемента этого справочника.")
		}
	}
	return nil
}

// countJSONFields enforces wire spelling before Go's case-insensitive struct decoder.
func countJSONFields(data []byte, path string, allowed ...string) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		if e, ok := err.(*json.UnmarshalTypeError); ok && path != "" {
			e.Field = path
		}
		return nil, err
	}
	if fields == nil {
		if path == "" {
			return nil, fmt.Errorf("count input must be a JSON object")
		}
		return nil, fmt.Errorf("аргумент %q должен быть объектом, а не null", path)
	}
	for key := range fields {
		accepted := false
		for _, name := range allowed {
			if key == name {
				accepted = true
				break
			}
		}
		if !accepted {
			if path != "" {
				key = path + "." + key
			}
			return nil, fmt.Errorf("json: unknown field %q", key)
		}
	}
	return fields, nil
}

// UnmarshalJSON refuses unsupported spelling and null filters rather than silently dropping them.
func (r *RecordCountRequest) UnmarshalJSON(data []byte) error {
	fields, err := countJSONFields(data, "", "object_type", "object_name", "period", "organization")
	if err != nil {
		return err
	}
	if raw, ok := fields["period"]; ok {
		if _, err := countJSONFields(raw, "period", "field", "start", "end"); err != nil {
			return err
		}
	}
	if raw, ok := fields["organization"]; ok {
		organization, err := countJSONFields(raw, "organization", "field", "reference")
		if err != nil {
			return err
		}
		if raw, ok := organization["reference"]; ok {
			if _, err := countJSONFields(raw, "organization.reference", "catalog_name", "uuid"); err != nil {
				return err
			}
		}
	}
	type plain RecordCountRequest
	var v plain
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil {
		return err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("one count request object is required")
	}
	*r = RecordCountRequest(v)
	return nil
}

// CountRecords counts permitted rows using the fixed native endpoint and this client's transport.
func (c *Client) CountRecords(ctx context.Context, r RecordCountRequest) (*RecordCountResult, error) {
	if err := validateCountRequest(r); err != nil {
		return nil, err
	}
	if c == nil {
		return nil, fmt.Errorf("live connection is required")
	}
	var wire struct {
		ObjectType   string             `json:"object_type"`
		ObjectName   string             `json:"object_name"`
		Count        *int64             `json:"count"`
		Period       *CountPeriod       `json:"period"`
		Organization *CountOrganization `json:"organization"`
	}
	if err := c.Post(ctx, "/count", r, &wire); err != nil {
		return nil, err
	}
	if wire.Count == nil || *wire.Count < 0 || wire.ObjectType != r.ObjectType || !strings.EqualFold(wire.ObjectName, r.ObjectName) || !reflect.DeepEqual(wire.Period, r.Period) || !reflect.DeepEqual(wire.Organization, r.Organization) {
		return nil, fmt.Errorf("Данные от 1С не прошли проверку. Сверьте object_type, object_name, period и organization с запросом. В count нужно целое число от 0 до 9223372036854775807.")
	}
	return &RecordCountResult{wire.ObjectType, wire.ObjectName, *wire.Count, wire.Period, wire.Organization}, nil
}
