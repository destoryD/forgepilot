package pilot

import (
	"encoding/json"
	"maps"
	"reflect"
	"strings"
	"time"

	"forgepilot/internal/jsoncheck"
)

//go:generate go test -run ^TestStorageFieldManifest$ -count=1 -write-state-fields

var (
	stateFields  = storageFields()
	stateObject  = storedPolicySchema()
	configObject = jsoncheck.New("pilot.Config", configFieldsSchema()).WithFieldCheck(validPolicyField)
)

// Historical settings tolerate extensions. Reserve role filters on model
// records so a misplaced restriction cannot be mistaken for an extension.
// Keep the manifest limited to fields the application can actually write.
func storedPolicySchema() *jsoncheck.Schema {
	spec := maps.Clone(stateFields)
	for _, record := range []string{"agent.Profile", "pilot.OptionalAgent", "agent.Fallback", "pilot.ModelTarget"} {
		spec[record] = maps.Clone(spec[record])
		spec[record]["advice_from"] = "[]"
		spec[record]["repositories"] = "[]"
	}
	return jsoncheck.New("pilot.State", spec).WithFieldCheck(validPolicyField)
}

// Only inspect known policy fields. Receipts and historical extensions may
// use the same names. Check before null becomes a wildcard or default and
// before a tiny unit price can turn into an instruction to inherit.
func validPolicyField(record, field string, token json.Token) bool {
	switch record {
	case "pilot.State":
		return field != "token_archive" || token == json.Delim('{')
	case "pilot.Schedule":
		return field != "last_added_known" || token == true
	case "pilot.tokenArchive":
		if field == "incomplete_through" {
			day, ok := token.(string)
			return ok && validTokenDay(day)
		}
		return field == "rows" && token == json.Delim('[')
	case "pilot.tokenBucket":
		if field != "cost_usd" {
			return token != nil
		}
	case "pilot.Config", "pilot.fields":
		if field != "daily_usd" && field != "input_per_million_usd" && field != "output_per_million_usd" {
			return true
		}
	case "pilot.Repo":
		if field != "daily_usd" {
			return true
		}
	case "agent.Profile", "pilot.OptionalAgent", "pilot.Specialist", "agent.Fallback", "pilot.ModelTarget":
		switch field {
		case "advice_from", "repositories":
			return record == "pilot.Specialist" && token == json.Delim('[')
		case "model", "provider", "when":
			_, ok := token.(string)
			return ok
		case "daily_usd", "attempt_usd", "input_per_million_usd", "output_per_million_usd",
			"cache_read_per_million_usd", "cache_write_per_million_usd":
		default:
			return true
		}
	case "pilot.ModelRoute":
		if field != "max_attempt_usd" {
			return token != nil
		}
	default:
		return true
	}
	number, ok := token.(json.Number)
	if !ok {
		return false
	}
	_, valid := budgetNumber(number)
	return valid
}

// Null and nonzero amounts rounded to zero must not remove a limit or
// silently inherit a default. Exponent digits do not make 0e-400 nonzero.
func budgetNumber(number json.Number) (float64, bool) {
	amount, err := number.Float64()
	if err != nil {
		return 0, false
	}
	if amount == 0 {
		mantissa, _, _ := strings.Cut(strings.ToLower(number.String()), "e")
		if strings.ContainsAny(mantissa, "123456789") {
			return 0, false
		}
	}
	return amount, true
}

func configFieldsSchema() jsoncheck.Records {
	spec := jsoncheck.Records{}
	describe(spec, reflect.TypeFor[Config]())
	return spec
}

// Derive canonical names from the same structs used for decoding. The
// maintenance tool uses a generated copy, checked by TestStorageFieldManifest.
func storageFields() jsoncheck.Records {
	// Only editable Config fields can be saved under settings.values and
	// history[].values. Their Go type is RawMessage until overlay is applied.
	spec := jsoncheck.Records{"pilot.fields": {}}
	overrides := spec["pilot.fields"]
	cfg := reflect.TypeFor[Config]()
	for i := range cfg.NumField() {
		field := cfg.Field(i)
		key, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if fieldName(key, true) != "" {
			overrides[key] = describe(spec, field.Type)
		}
	}
	describe(spec, reflect.TypeFor[State]())
	return spec
}

// Only JSON field names, arrays and map boundaries are needed here. The
// standard decoder remains responsible for syntax and concrete value types.
func describe(spec jsoncheck.Records, typ reflect.Type) string {
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	if typ == reflect.TypeFor[time.Time]() || typ == reflect.TypeFor[json.RawMessage]() || typ == reflect.TypeFor[scheduleLimit]() {
		return ""
	}
	name := typ.String()
	if _, known := spec[name]; known {
		return name
	}
	switch typ.Kind() {
	case reflect.Map:
		return "*" + describe(spec, typ.Elem())
	case reflect.Slice, reflect.Array:
		return "[]" + describe(spec, typ.Elem())
	case reflect.Struct:
		row := map[string]string{}
		spec[name] = row
		for i := range typ.NumField() {
			field := typ.Field(i)
			key, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			if !field.IsExported() || key == "-" {
				continue
			}
			target := describe(spec, field.Type)
			if key == "" && field.Anonymous && spec[target] != nil {
				for k, v := range spec[target] {
					row[k] = v
				}
				continue
			}
			if key == "" {
				key = field.Name
			}
			row[key] = target
		}
		return name
	}
	return ""
}

func decodeStoredState(raw []byte, dst *State) bool {
	// encoding/json decodes null into an int as if the field were absent.
	// Only receipt-bound tasks require a concrete issue number when present.
	var nullIssues []int
	var nullVersion, nullAttemptFlag bool
	valid := stateObject.ObjectWithNulls(raw, 128, func(record, field string, index int) {
		switch record {
		case "pilot.Task":
			if field == "issue_number" && index >= 0 {
				nullIssues = append(nullIssues, index)
			}
		case "pilot.preferences":
			nullVersion = nullVersion || field == "version"
		case "pilot.AttemptRecord":
			nullAttemptFlag = nullAttemptFlag || field == "replay" || field == "simulated"
		}
	})
	// A verified zero needs an explicit count. Preserve its presence in the
	// same decode pass without changing ScheduleView's embedded JSON fields.
	var stored struct {
		*State
		Schedules []struct {
			Schedule
			Added *int `json:"last_added"`
		} `json:"schedules"`
	}
	stored.State = dst
	if !valid || json.Unmarshal(raw, &stored) != nil || !dst.unwrapRestore() || len(stored.Schedules) > maxSchedules {
		return false
	}
	if stored.Schedules != nil {
		dst.Schedules = make([]Schedule, len(stored.Schedules))
		for i, s := range stored.Schedules {
			if s.Added != nil {
				s.LastAdded = *s.Added
			} else if s.LastAddedKnown {
				return false
			}
			dst.Schedules[i] = s.Schedule
		}
	}
	if (nullVersion || nullAttemptFlag) && !dst.validClaimNulls(raw, nullVersion) {
		return false
	}
	if len(nullIssues) == 0 || len(dst.ScanReceipts) == 0 {
		return true
	}
	missing := make(map[string]bool, len(nullIssues))
	for _, i := range nullIssues {
		if i >= len(dst.Tasks) || dst.Tasks[i] == nil {
			return false
		}
		missing[dst.Tasks[i].ID] = true
	}
	for _, receipt := range dst.ScanReceipts {
		for _, id := range receipt.TaskIDs {
			if missing[id] {
				return false
			}
		}
	}
	return true
}
