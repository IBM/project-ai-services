package handlers

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin/binding"
	"github.com/go-playground/validator/v10"
)

// This file is the single place that turns request-binding errors into messages for the end user.
// A handler that reports a binding error with detail must do so through bindErrorMessage or
// queryErrorMessage, never through the raw error: gin's errors name Go structs, Go types and
// validator tags, which mean nothing to an API caller.
//
// Login, refresh and worker registration return a fixed "invalid payload" instead and do not use
// these helpers. That is acceptable; they must still never return the raw error.
//
//	if err := c.ShouldBindJSON(&req); err != nil {
//		c.JSON(http.StatusBadRequest, ErrorResponse{Error: bindErrorMessage(err)})
//		return
//	}
//
// A new binding tag needs no change here unless it deserves a specific message: unlisted tags
// read "<field> is invalid".

const (
	invalidBodyPrefix  = "Invalid request body"
	invalidQueryPrefix = "Invalid query parameters"
)

// init makes validation errors name fields the way the API does (e.g. "component_type") instead of
// by their Go name. It must run before the first validation, which caches field names.
//
// This configures gin's shared default validator, so it applies process-wide. This package is its
// only user today; anything else that reads FieldError.Field() or Namespace() will see API names.
// If the engine is not the default *validator.Validate, nothing is registered and messages fall
// back to Go field names; the tests catch that.
func init() {
	v, ok := binding.Validator.Engine().(*validator.Validate)
	if !ok {
		return
	}

	v.RegisterTagNameFunc(apiFieldName)
}

// apiFieldName returns the name a struct field has in the request: its json, form or uri name.
// An empty result makes the validator fall back to the Go field name.
func apiFieldName(f reflect.StructField) string {
	for _, key := range []string{"json", "form", "uri"} {
		name, _, _ := strings.Cut(f.Tag.Get(key), ",")
		if name != "" && name != "-" {
			return name
		}
	}

	return ""
}

// bindErrorMessage turns an error from ShouldBindJSON into a message for the end user.
func bindErrorMessage(err error) string {
	return describeBindError(invalidBodyPrefix, "the body", err)
}

// queryErrorMessage turns an error from ShouldBindQuery into a message for the end user.
func queryErrorMessage(err error) string {
	return describeBindError(invalidQueryPrefix, "the query", err)
}

// describeBindError builds "<prefix>: <details>" for a binding error. subject names the thing that
// was bound ("the body"), for errors that concern it as a whole.
func describeBindError(prefix, subject string, err error) string {
	if detail := bindErrorDetail(subject, err); detail != "" {
		return prefix + ": " + detail
	}

	return prefix
}

// bindErrorDetail explains err, or returns "" when it is not an error it knows how to explain.
func bindErrorDetail(subject string, err error) string {
	var (
		validationErrs validator.ValidationErrors
		syntaxErr      *json.SyntaxError
		typeErr        *json.UnmarshalTypeError
		numErr         *strconv.NumError
		tooLargeErr    *http.MaxBytesError
	)

	switch {
	case errors.As(err, &validationErrs):
		return joinFieldErrors(validationErrs)
	case errors.Is(err, io.EOF):
		return subject + " is empty"
	case errors.As(err, &syntaxErr), errors.Is(err, io.ErrUnexpectedEOF):
		return subject + " is not valid JSON"
	case errors.As(err, &typeErr):
		return typeMismatchMessage(subject, typeErr)
	case errors.As(err, &numErr):
		return numberErrorMessage(numErr)
	case errors.As(err, &tooLargeErr):
		return subject + " is too large"
	default:
		return ""
	}
}

func joinFieldErrors(errs validator.ValidationErrors) string {
	msgs := make([]string, 0, len(errs))
	for _, fe := range errs {
		msgs = append(msgs, fieldErrorMessage(fe))
	}

	return strings.Join(msgs, "; ")
}

// typeMismatchMessage explains a JSON value whose type does not fit the field,
// e.g. "name must be text". Field is the JSON path of the value, empty for the whole body.
func typeMismatchMessage(subject string, e *json.UnmarshalTypeError) string {
	field := e.Field
	if field == "" {
		field = subject
	}

	return fmt.Sprintf("%s must be %s", field, friendlyType(e.Type))
}

// friendlyType describes a Go type the way an API user would: by the JSON value it takes.
func friendlyType(t reflect.Type) string {
	if t == nil {
		return "of a different type"
	}

	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	switch t.Kind() { //nolint:exhaustive // other kinds fall back to a generic description
	case reflect.String:
		return "text"
	case reflect.Bool:
		return "true or false"
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "a whole number"
	case reflect.Float32, reflect.Float64:
		return "a number"
	case reflect.Slice, reflect.Array:
		return "a list"
	case reflect.Map, reflect.Struct:
		return "an object"
	default:
		return "of a different type"
	}
}

// maxQuotedValueRunes caps how much of a rejected query value is echoed back to the caller.
const maxQuotedValueRunes = 50

// numberErrorMessage explains a query value that could not be parsed. gin does not say which
// parameter failed, so the message quotes the offending value, shortened if it is long.
func numberErrorMessage(e *strconv.NumError) string {
	num := truncateRunes(e.Num, maxQuotedValueRunes)

	if errors.Is(e.Err, strconv.ErrRange) {
		return fmt.Sprintf("%q is out of range", num)
	}

	switch e.Func {
	case "ParseBool":
		return fmt.Sprintf("%q is not true or false", num)
	case "ParseInt", "ParseUint":
		return fmt.Sprintf("%q is not a whole number", num)
	default:
		return fmt.Sprintf("%q is not a valid number", num)
	}
}

// truncateRunes shortens s to at most n runes, marking the cut with "...".
func truncateRunes(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}

	return string(runes[:n]) + "..."
}

// fixedMessages are the rules whose message does not depend on the rule's parameter.
var fixedMessages = map[string]string{
	"required":             "is required",
	"required_if":          "is required",
	"required_unless":      "is required",
	"required_with":        "is required",
	"required_with_all":    "is required",
	"required_without":     "is required",
	"required_without_all": "is required",
	"email":                "must be a valid email address",
	"url":                  "must be a valid URL",
	"http_url":             "must be a valid URL",
	"uri":                  "must be a valid URI",
	"uuid":                 "must be a valid UUID",
	"uuid3":                "must be a valid UUID",
	"uuid4":                "must be a valid UUID",
	"uuid5":                "must be a valid UUID",
	"ip":                   "must be a valid IP address",
	"ipv4":                 "must be a valid IPv4 address",
	"ipv6":                 "must be a valid IPv6 address",
	"hostname":             "must be a valid hostname",
	"hostname_rfc1123":     "must be a valid hostname",
	"fqdn":                 "must be a valid domain name",
	"alpha":                "may only contain letters",
	"alphanum":             "may only contain letters and digits",
	"numeric":              "must be a number",
	"number":               "must be a whole number",
	"boolean":              "must be true or false",
	"ascii":                "may only contain ASCII characters",
	"lowercase":            "must be lowercase",
	"uppercase":            "must be uppercase",
	"json":                 "must be valid JSON",
	"base64":               "must be valid base64",
	"unique":               "must not contain duplicate values",
}

// limit is the message of a size rule, for numbers and for things that have a length.
type limit struct {
	numeric string // takes the parameter
	counted string // takes the parameter and the noun that is counted
}

var limitMessages = map[string]limit{
	"min": {numeric: "must be at least %s", counted: "must have at least %s %s"},
	"gte": {numeric: "must be at least %s", counted: "must have at least %s %s"},
	"max": {numeric: "must be at most %s", counted: "must have at most %s %s"},
	"lte": {numeric: "must be at most %s", counted: "must have at most %s %s"},
	"gt":  {numeric: "must be greater than %s", counted: "must have more than %s %s"},
	"lt":  {numeric: "must be less than %s", counted: "must have fewer than %s %s"},
	"len": {numeric: "must be equal to %s", counted: "must have exactly %s %s"},
}

// paramMessages are the rules whose message quotes the rule's parameter.
var paramMessages = map[string]string{
	"eq":         "must be equal to %s",
	"ne":         "must not be equal to %s",
	"contains":   "must contain %q",
	"excludes":   "must not contain %q",
	"startswith": "must start with %q",
	"endswith":   "must end with %q",
	"datetime":   "must be a date and time in the format %s",
}

// fieldErrorMessage describes one failed validation rule, naming the field by its path in the
// request, e.g. "services[0].components[0].component_type is required".
func fieldErrorMessage(fe validator.FieldError) string {
	// The namespace starts with the Go struct name, which is not part of the request.
	_, field, found := strings.Cut(fe.Namespace(), ".")
	if !found {
		field = fe.Field()
	}

	return field + " " + ruleMessage(fe)
}

// ruleMessage describes the rule a field failed, without the field's name.
func ruleMessage(fe validator.FieldError) string {
	tag := fe.Tag()

	if msg, ok := fixedMessages[tag]; ok {
		return msg
	}

	if l, ok := limitMessages[tag]; ok {
		return limitMessage(fe, l)
	}

	if tag == "oneof" {
		return "must be one of: " + strings.Join(strings.Fields(fe.Param()), ", ")
	}

	if format, ok := paramMessages[tag]; ok {
		return fmt.Sprintf(format, fe.Param())
	}

	return "is invalid"
}

// limitMessage words a size rule for the field's type: a number is compared by value, a string
// by its characters, a list or map by its items.
func limitMessage(fe validator.FieldError, l limit) string {
	noun := countedNoun(fe)
	if noun == "" {
		return fmt.Sprintf(l.numeric, fe.Param())
	}

	return fmt.Sprintf(l.counted, fe.Param(), noun)
}

// countedNoun names what a size rule counts for the field's type, or "" when it compares a value.
func countedNoun(fe validator.FieldError) string {
	var noun string

	switch fe.Kind() { //nolint:exhaustive // other kinds are compared by value
	case reflect.String:
		noun = "character"
	case reflect.Slice, reflect.Array, reflect.Map:
		noun = "item"
	default:
		return ""
	}

	if fe.Param() != "1" {
		noun += "s"
	}

	return noun
}
