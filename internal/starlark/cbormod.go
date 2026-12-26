package starlark

import (
	"fmt"
	"reflect"

	"github.com/fxamacker/cbor/v2"
	sk "go.starlark.net/starlark"
	"go.starlark.net/starlarkstruct"
)

// Adapters can exchange JSON-shaped documents on a CBOR transport. Limit
// decoder work here since Go builtins do not count toward VM execution steps.
var cborModule = &starlarkstruct.Module{
	Name: "cbor",
	Members: sk.StringDict{
		"decode": sk.NewBuiltin("cbor.decode", decodeCBOR),
		"encode": sk.NewBuiltin("cbor.encode", encodeCBOR),
	},
}

func decodeCBOR(_ *sk.Thread, fn *sk.Builtin, args sk.Tuple, kwargs []sk.Tuple) (sk.Value, error) {
	var raw string
	if err := sk.UnpackArgs(fn.Name(), args, kwargs, "raw", &raw); err != nil {
		return nil, err
	}
	mode, err := (cbor.DecOptions{
		DefaultMapType:   reflect.TypeFor[map[string]any](),
		DupMapKey:        cbor.DupMapKeyEnforcedAPF,
		MaxArrayElements: 4096,
		MaxMapPairs:      4096,
		MaxNestedLevels:  32,
		TagsMd:           cbor.TagsForbidden,
	}).DecMode()
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	if err := mode.Unmarshal([]byte(raw), &doc); err != nil || doc == nil {
		return sk.None, nil
	}
	return GoToStarlark(doc)
}

func encodeCBOR(_ *sk.Thread, fn *sk.Builtin, args sk.Tuple, kwargs []sk.Tuple) (sk.Value, error) {
	var doc *sk.Dict
	var fields *sk.List
	if err := sk.UnpackArgs(fn.Name(), args, kwargs, "doc", &doc, "epoch_fields?", &fields); err != nil {
		return nil, err
	}
	value, err := StarlarkToGo(doc)
	if err != nil {
		return nil, err
	}
	if fields != nil {
		names := make(map[string]bool, fields.Len())
		for i := range fields.Len() {
			name, ok := sk.AsString(fields.Index(i))
			if !ok {
				return nil, fmt.Errorf("%s: epoch fields must be strings", fn.Name())
			}
			names[name] = true
		}
		tagEpochs(value, names)
	}
	mode, err := cbor.CoreDetEncOptions().EncMode()
	if err != nil {
		return nil, err
	}
	raw, err := mode.Marshal(value)
	if err != nil {
		return nil, err
	}
	return sk.String(raw), nil
}

// Smithy RPCv2 requires CBOR tag 1 on timestamps, even for whole seconds.
// Walk only the converted Go copy, preserving the caller's document.
func tagEpochs(value any, names map[string]bool) {
	switch v := value.(type) {
	case []any:
		for _, item := range v {
			tagEpochs(item, names)
		}
	case map[string]any:
		for k, item := range v {
			if names[k] {
				switch item.(type) {
				case int64, float64:
					v[k] = cbor.Tag{Number: 1, Content: item}
					continue
				}
			}
			tagEpochs(item, names)
		}
	}
}
