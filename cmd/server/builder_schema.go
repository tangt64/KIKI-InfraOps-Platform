package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"sort"
	"strings"
)

var errBuilderSchemaUnavailable = errors.New("러너에서 모듈 옵션 문서를 읽을 수 없습니다.")

type builderDocumentError struct {
	cause *builderOptionError
	block int
	root  string
	doc   ansibleOptionDoc
}

func (e *builderDocumentError) Error() string { return e.cause.Error() }
func (e *builderDocumentError) Unwrap() error { return e.cause }

type builderDocumentErrors []*builderDocumentError

func (issues builderDocumentErrors) Error() string {
	return errors.Join(issues.Unwrap()...).Error()
}

func (issues builderDocumentErrors) Unwrap() []error {
	out := make([]error, len(issues))
	for i, issue := range issues {
		out[i] = issue
	}
	return out
}

func builderSchemaLoader(ctx context.Context) func(string) (ansibleModuleSchema, error) {
	cache := map[string]ansibleModuleSchema{}
	return func(module string) (ansibleModuleSchema, error) {
		if schema, ok := cache[module]; ok {
			return schema, nil
		}
		schema, err := readAnsibleModuleSchema(ctx, module)
		if err != nil {
			return schema, errBuilderSchemaUnavailable
		}
		cache[module] = schema
		return schema, nil
	}
}

func validateBuilderSchema(block int, module string, arguments any, schema ansibleModuleSchema) (builderDocumentErrors, error) {
	data, err := json.Marshal(arguments)
	if err != nil {
		return nil, err
	}
	var options map[string]any
	if err := json.Unmarshal(data, &options); err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(schema.Options))
	for key := range schema.Options {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var issues builderDocumentErrors
	for _, key := range keys {
		option := schema.Options[key]
		value, found := options[key]
		delete(options, key)
		checkBuilderOption(value, found, option, key, func(path, rule string) {
			issues = append(issues, &builderDocumentError{&builderOptionError{module, path, rule}, block, key, option})
		})
	}
	if len(options) != 0 {
		return nil, &builderOptionError{module, "options", "contain an option absent from the runner documentation"}
	}
	return issues, nil
}

func checkBuilderOption(value any, found bool, option ansibleOptionDoc, path string, report func(string, string)) {
	if !found || value == nil {
		if option.Required {
			report(path, "required by runner documentation; expected "+option.Type)
		} else if found {
			report(path, "must not be null")
		}
		return
	}
	if !matchesBuilderType(value, option.Type) {
		report(path, "must have type "+option.Type)
		return
	}
	items, isList := value.([]any)
	if isList && option.Type == "list" {
		element := ansibleOptionDoc{Type: option.Elements, Choices: option.Choices, Suboptions: option.Suboptions}
		for i, item := range items {
			childPath := fmt.Sprintf("%s[%d]", path, i)
			if item == nil || !matchesBuilderType(item, element.Type) {
				report(childPath, "list elements must have type "+element.Type)
				continue
			}
			checkBuilderOption(item, true, element, childPath, report)
		}
		return
	}
	if args, ok := value.(map[string]any); ok && len(option.Suboptions) > 0 {
		var keys []string
		for key := range option.Suboptions {
			keys = append(keys, key)
		}
		for key := range args {
			if _, known := option.Suboptions[key]; !known {
				keys = append(keys, key)
			}
		}
		sort.Strings(keys)
		for _, key := range keys {
			child, known := option.Suboptions[key]
			if !known {
				report(path, "unknown suboption "+key)
				continue
			}
			v, found := args[key]
			checkBuilderOption(v, found, child, path+"."+key, report)
		}
	}
	if len(option.Choices) > 0 && !slices.ContainsFunc(option.Choices, func(choice any) bool { return reflect.DeepEqual(choice, value) }) {
		choices, _ := json.Marshal(option.Choices)
		report(path, fmt.Sprintf("must be one of %s", choices))
	}
}

func matchesBuilderType(value any, kind string) bool {
	switch kind {
	case "", "raw", "any":
		return true
	case "str", "path":
		_, ok := value.(string)
		return ok
	case "int":
		number, ok := value.(float64)
		return ok && math.Trunc(number) == number
	case "float":
		_, ok := value.(float64)
		return ok
	case "bool":
		_, ok := value.(bool)
		return ok
	case "list":
		_, ok := value.([]any)
		return ok
	case "dict":
		_, ok := value.(map[string]any)
		return ok
	default:
		return false
	}
}

func checkBuilderFindPaths(options map[string]any) error {
	paths, _ := options["paths"].([]any)
	if len(paths) == 0 {
		return &builderOptionError{"ansible.builtin.find", "paths", "must contain at least one absolute directory"}
	}
	for _, value := range paths {
		path, ok := value.(string)
		if !ok || !strings.HasPrefix(path, "/") || len(path) > 500 || strings.ContainsAny(path, "{}\r\n\x00") {
			return &builderOptionError{"ansible.builtin.find", "paths", "must contain only literal absolute directories"}
		}
	}
	return nil
}
