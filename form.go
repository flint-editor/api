package main

// A form view's field records (protocol 1.1, feature view-form). The SDK's FormField has no way
// to add the "lines" and "range" records, so the fields are encoded here and sent with Patch.Raw.

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/flint-editor/extension-protocol/go/flintext"
)

type formField struct {
	Key, Type   string
	Row, Weight int
	Label       string
	extra       []byte
}

func newField(key, typ string, row, weight int, label string) *formField {
	return &formField{Key: key, Type: typ, Row: row, Weight: weight, Label: oneLine(label)}
}

// Record adds a record: "NAME ARGS..." and its data.
func (f *formField) Record(head string, data []byte) *formField {
	f.extra = append(f.extra, fmt.Sprintf("%s %d\n", head, len(data))...)
	f.extra = append(f.extra, data...)
	return f
}

// Value sets the value when seq is the field's count of the user's edits, and when it is made.
func (f *formField) Value(seq int64, v string) *formField {
	return f.Record("value "+strconv.FormatInt(seq, 10), []byte(v))
}

func (f *formField) Placeholder(s string) *formField {
	return f.Record("placeholder", []byte(oneLine(s)))
}
func (f *formField) Options(opts ...string) *formField {
	return f.Record("options", []byte(strings.Join(opts, "\n")))
}
func (f *formField) Msg(severity, text string) *formField {
	return f.Record("msg "+severity, []byte(oneLine(text)))
}
func (f *formField) Primary() *formField { return f.Record("primary", nil) }

// Lines is an area's height.
func (f *formField) Lines(n int) *formField { return f.Record("lines "+strconv.Itoa(n), nil) }

func (f *formField) bytes() []byte {
	out := []byte(fmt.Sprintf("%s %s %d %d %d %d\n", f.Key, f.Type, f.Row, f.Weight, len(f.Label), len(f.extra)))
	out = append(out, f.Label...)
	return append(out, f.extra...)
}

// formOp adds the op that sets the whole form.
func formOp(p *flintext.Patch, fields []*formField) *flintext.Patch {
	var data []byte
	for _, f := range fields {
		data = append(data, f.bytes()...)
	}
	return p.Raw(fmt.Sprintf("form %d", len(fields)), data)
}
