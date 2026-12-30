package pilot

import (
	"encoding/json"
	"reflect"
	"strings"
	"time"

	"forgepilot/internal/jsoncheck"
)

//go:generate go test -run ^TestStorageFieldManifest$ -count=1 -write-state-fields

var (
	stateFields  = storageFields()
	stateObject  = jsoncheck.New("pilot.State", stateFields)
	configObject = jsoncheck.New("pilot.Config", configFieldsSchema())
)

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
	if !valid || json.Unmarshal(raw, dst) != nil || !dst.unwrapRestore() {
		return false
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
