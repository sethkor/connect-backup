package connect_backup

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The backup file format.
//
// Every backup so far was written by aws-sdk-go v1's private jsonutil package, and restores read it back with the
// same package. encodeBackup and decodeBackup replace it, keeping the format byte for byte, so the SDK can change
// (https://github.com/sethkor/connect-backup/issues/57) without changing what a backup holds or which backups restore:
//
//   - objects list their members by name, in byte order (the order v1's structs declared them in), with no spaces
//   - unset members are left out (see unset); set ones are written, zero or not
//   - timestamps are epoch seconds, a JSON number with up to three decimals (milliseconds)
//   - strings escape only '"', '\\' and control characters: "<", ">", "&" and non-ASCII are written as they are
//   - map keys are sorted; []byte is base64
//   - a union (an SDK interface whose members are its kinds, such as an evaluation form's items) is an object with
//     one member, named for its kind, as Connect's API sends it: {"Section":{...}}. Only the unions listed in unions
//     are written; any other interface is written as its value, which can't be read back.
//
// encoding/json can't be used: it writes timestamps as RFC 3339 strings and refuses epoch seconds when reading.

var (
	timeType      = reflect.TypeOf(time.Time{})
	millisPerSec  = new(big.Float).SetInt64(1e3)
	errNotPointer = errors.New("decodeBackup needs a non-nil pointer")
)

// unionType is one SDK union: its interface type, and its member types (each a pointer to a struct with one member,
// Value) by the name the backup format gives them, the member type's name less the interface's name and "Member"
type unionType struct {
	iface  reflect.Type
	byName map[string]reflect.Type
	byType map[reflect.Type]string
}

// unionOf lists union iface (a nil pointer to the interface) and its members (pointers to each member type)
func unionOf(iface interface{}, members ...interface{}) unionType {
	u := unionType{iface: reflect.TypeOf(iface).Elem(), byName: map[string]reflect.Type{},
		byType: map[reflect.Type]string{}}
	prefix := u.iface.Name() + "Member"
	for _, m := range members {
		t := reflect.TypeOf(m)
		name := strings.TrimPrefix(t.Elem().Name(), prefix)
		u.byName[name] = t
		u.byType[t] = name
	}
	return u
}

// unions are the unions the backup format reads and writes, by interface type
var unions = unionsByType(evaluationFormUnions, metricUnions)

func unionsByType(lists ...[]unionType) map[reflect.Type]unionType {
	m := map[reflect.Type]unionType{}
	for _, list := range lists {
		for _, u := range list {
			m[u.iface] = u
		}
	}
	return m
}

// encodeUnion writes v, a non-nil value of union u, as an object with one member, named for v's kind. A kind this
// version doesn't know (types.UnknownUnionMember, a newer API's) is an error: written without it, the object would
// restore wrong.
func encodeUnion(buf *bytes.Buffer, v reflect.Value, u unionType) error {
	member := v.Elem()
	if member.Kind() == reflect.Pointer && member.IsNil() {
		return fmt.Errorf("backup format: %s: a nil %s", u.iface, member.Type())
	}
	name, ok := u.byType[member.Type()]
	if !ok {
		return fmt.Errorf("backup format: %s: a kind this version can't back up (%s)", u.iface, member.Type())
	}
	buf.WriteByte('{')
	writeJSONString(buf, name)
	buf.WriteByte(':')
	if err := encodeValue(buf, member.Elem().FieldByName("Value")); err != nil {
		return err
	}
	buf.WriteByte('}')
	return nil
}

// decodeUnion sets v, of union u, from data, an object with one member naming its kind
func decodeUnion(v reflect.Value, data interface{}, u unionType) error {
	obj, ok := data.(map[string]interface{})
	if !ok || len(obj) != 1 {
		return fmt.Errorf("backup format: %s: want an object with one member, got %v", u.iface, data)
	}
	for name, value := range obj {
		t, ok := u.byName[name]
		if !ok {
			return fmt.Errorf("backup format: %s: a kind this version can't restore (%q)", u.iface, name)
		}
		member := reflect.New(t.Elem())
		if err := decodeValue(member.Elem().FieldByName("Value"), value); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		v.Set(member)
	}
	return nil
}

// encodeBackup returns v as a backup file's content
func encodeBackup(v interface{}) ([]byte, error) {
	var buf bytes.Buffer
	err := encodeValue(&buf, reflect.ValueOf(v))
	return buf.Bytes(), err
}

// encodeValue writes v. A nil pointer writes nothing, as jsonutil did: a struct member that's nil is left out before
// this is reached, so that only matters for a nil inside a list or map, which the SDKs don't return.
func encodeValue(buf *bytes.Buffer, v reflect.Value) error {
	if v.Kind() == reflect.Interface && !v.IsNil() {
		if u, ok := unions[v.Type()]; ok {
			return encodeUnion(buf, v, u)
		}
	}
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return nil
		}
		v = v.Elem()
	}
	if !v.IsValid() {
		return nil
	}

	if v.Type() == timeType {
		encodeTime(buf, v.Interface().(time.Time))
		return nil
	}

	switch v.Kind() {
	case reflect.Struct:
		return encodeStruct(buf, v)
	case reflect.Slice:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			if !v.IsNil() {
				buf.WriteByte('"')
				buf.WriteString(base64.StdEncoding.EncodeToString(v.Bytes()))
				buf.WriteByte('"')
			}
			return nil
		}
		buf.WriteByte('[')
		for i := 0; i < v.Len(); i++ {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := encodeValue(buf, v.Index(i)); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
		return nil
	case reflect.Map:
		if v.Type().Key().Kind() != reflect.String {
			return fmt.Errorf("backup format: unsupported map key type %s", v.Type().Key())
		}
		keys := v.MapKeys()
		sort.Slice(keys, func(i, j int) bool { return keys[i].String() < keys[j].String() })
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			writeJSONString(buf, k.String())
			buf.WriteByte(':')
			if err := encodeValue(buf, v.MapIndex(k)); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
		return nil
	case reflect.String:
		writeJSONString(buf, v.String())
	case reflect.Bool:
		buf.WriteString(strconv.FormatBool(v.Bool()))
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		buf.WriteString(strconv.FormatInt(v.Int(), 10))
	case reflect.Float32, reflect.Float64:
		f := v.Float()
		switch {
		case math.IsNaN(f):
			writeJSONString(buf, "NaN")
		case math.IsInf(f, 1):
			writeJSONString(buf, "Infinity")
		case math.IsInf(f, -1):
			writeJSONString(buf, "-Infinity")
		default:
			// At the value's own precision: a float32 (a user proficiency's Level) is written as its shortest form,
			// 3.3 rather than 3.299999952316284
			buf.WriteString(strconv.FormatFloat(f, 'f', -1, v.Type().Bits()))
		}
	default:
		return fmt.Errorf("backup format: unsupported type %s", v.Type())
	}
	return nil
}

// jsonField is a struct member as the backup format names it, and its index (FieldByIndex: a member of an embedded
// struct has two)
type jsonField struct {
	name  string
	index []int
}

// jsonFields lists the exported members of struct type t, sorted by name. The members of an embedded struct (one
// that isn't a pointer) are listed as t's own, as encoding/json does, so a backup type can add members to an SDK
// type (userBackup) and still write and read the SDK type's file.
func jsonFields(t reflect.Type) []jsonField {
	var fields []jsonField
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.PkgPath != "" {
			continue
		}
		if f.Anonymous && f.Type.Kind() == reflect.Struct {
			for _, inner := range jsonFields(f.Type) {
				fields = append(fields, jsonField{name: inner.name, index: append([]int{i}, inner.index...)})
			}
			continue
		}
		fields = append(fields, jsonField{name: f.Name, index: []int{i}})
	}
	sort.SliceStable(fields, func(i, j int) bool { return fields[i].name < fields[j].name })
	return fields
}

// unset reports whether a struct member is left out of a backup: a nil pointer, slice, map or interface, or an empty
// string-valued member (an enum that wasn't set).
//
// aws-sdk-go v1 held every member by pointer, so it left out exactly what the API didn't send. v2 holds members with a
// default by value (RoutingProfile.IsDefault, UserPhoneConfig.AutoAccept, UserPhoneConfig.AfterContactWorkTimeLimit,
// RoutingProfileQueueConfigSummary.Delay, a data table's Validation's bounds, a workspace theme's InvertActionsColors)
// and can't tell one the API didn't send from its zero, so those are always written, false or 0 included: as v1 wrote them for every value Connect returned. Restore
// reads a missing one as the same zero.
func unset(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Map, reflect.Interface:
		return v.IsNil()
	case reflect.String:
		return v.Len() == 0
	}
	return false
}

func encodeStruct(buf *bytes.Buffer, v reflect.Value) error {
	buf.WriteByte('{')
	first := true
	for _, f := range jsonFields(v.Type()) {
		member := v.FieldByIndex(f.index)
		if unset(member) {
			continue
		}
		if !first {
			buf.WriteByte(',')
		}
		first = false
		writeJSONString(buf, f.name)
		buf.WriteByte(':')
		if err := encodeValue(buf, member); err != nil {
			return err
		}
	}
	buf.WriteByte('}')
	return nil
}

// encodeTime writes epoch seconds to the millisecond
func encodeTime(buf *bytes.Buffer, t time.Time) {
	ms := t.UTC().Truncate(time.Millisecond).UnixNano() / int64(time.Millisecond)
	buf.WriteString(strconv.FormatFloat(float64(ms)/1e3, 'f', -1, 64))
}

const hexDigits = "0123456789abcdef"

// writeJSONString writes s quoted, escaping only what JSON requires
func writeJSONString(buf *bytes.Buffer, s string) {
	buf.WriteByte('"')
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '"':
			buf.WriteString(`\"`)
		case '\\':
			buf.WriteString(`\\`)
		case '\b':
			buf.WriteString(`\b`)
		case '\f':
			buf.WriteString(`\f`)
		case '\r':
			buf.WriteString(`\r`)
		case '\t':
			buf.WriteString(`\t`)
		case '\n':
			buf.WriteString(`\n`)
		default:
			if c < 0x20 {
				buf.WriteString(`\u00`)
				buf.WriteByte(hexDigits[c>>4])
				buf.WriteByte(hexDigits[c&0xF])
			} else {
				buf.WriteByte(c)
			}
		}
	}
	buf.WriteByte('"')
}

// decodeBackup reads a backup file's content into v, a pointer to the struct, list or map it was written from. Members
// the file doesn't have stay as they are, and members v doesn't have are ignored, so a backup written by an older or
// newer version restores. Empty content is an error.
func decodeBackup(data []byte, v interface{}) error {
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return errNotPointer
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var out interface{}
	if err := dec.Decode(&out); err != nil {
		if err == io.EOF {
			return errors.New("backup format: the file is empty")
		}
		return err
	}
	return decodeValue(rv.Elem(), out)
}

// decodeValue sets v, which is settable, from data, a value encoding/json decoded with UseNumber. A JSON null leaves
// v as it is.
func decodeValue(v reflect.Value, data interface{}) error {
	if data == nil {
		return nil
	}
	if v.Kind() == reflect.Interface {
		if u, ok := unions[v.Type()]; ok {
			return decodeUnion(v, data, u)
		}
	}
	if v.Kind() == reflect.Pointer {
		elem := reflect.New(v.Type().Elem())
		if !v.IsNil() {
			elem = v
		}
		if err := decodeValue(elem.Elem(), data); err != nil {
			return err
		}
		v.Set(elem)
		return nil
	}

	if v.Type() == timeType {
		t, err := decodeTime(data)
		if err != nil {
			return err
		}
		v.Set(reflect.ValueOf(t))
		return nil
	}

	switch v.Kind() {
	case reflect.Struct:
		obj, ok := data.(map[string]interface{})
		if !ok {
			return fmt.Errorf("backup format: %s: want an object, got %T", v.Type(), data)
		}
		for _, f := range jsonFields(v.Type()) {
			if err := decodeValue(v.FieldByIndex(f.index), obj[f.name]); err != nil {
				return fmt.Errorf("%s: %w", f.name, err)
			}
		}
	case reflect.Slice:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			s, ok := data.(string)
			if !ok {
				return fmt.Errorf("backup format: %s: want a base64 string, got %T", v.Type(), data)
			}
			b, err := base64.StdEncoding.DecodeString(s)
			if err != nil {
				return err
			}
			v.SetBytes(b)
			return nil
		}
		list, ok := data.([]interface{})
		if !ok {
			return fmt.Errorf("backup format: %s: want a list, got %T", v.Type(), data)
		}
		s := reflect.MakeSlice(v.Type(), len(list), len(list))
		for i, item := range list {
			if err := decodeValue(s.Index(i), item); err != nil {
				return err
			}
		}
		v.Set(s)
	case reflect.Map:
		obj, ok := data.(map[string]interface{})
		if !ok || v.Type().Key().Kind() != reflect.String {
			return fmt.Errorf("backup format: %s: want an object, got %T", v.Type(), data)
		}
		if v.IsNil() {
			v.Set(reflect.MakeMap(v.Type()))
		}
		for k, item := range obj {
			elem := reflect.New(v.Type().Elem()).Elem()
			if err := decodeValue(elem, item); err != nil {
				return err
			}
			v.SetMapIndex(reflect.ValueOf(k).Convert(v.Type().Key()), elem)
		}
	case reflect.String:
		s, ok := data.(string)
		if !ok {
			return fmt.Errorf("backup format: %s: want a string, got %T", v.Type(), data)
		}
		v.SetString(s)
	case reflect.Bool:
		b, ok := data.(bool)
		if !ok {
			return fmt.Errorf("backup format: %s: want true or false, got %T", v.Type(), data)
		}
		v.SetBool(b)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, ok := data.(json.Number)
		if !ok {
			return fmt.Errorf("backup format: %s: want a number, got %T", v.Type(), data)
		}
		i, err := n.Int64()
		if err != nil {
			return fmt.Errorf("backup format: %s: %w", v.Type(), err)
		}
		if v.OverflowInt(i) {
			return fmt.Errorf("backup format: %s: %d is out of range", v.Type(), i)
		}
		v.SetInt(i)
	case reflect.Float32, reflect.Float64:
		f, err := decodeFloat(data)
		if err != nil {
			return fmt.Errorf("backup format: %s: %w", v.Type(), err)
		}
		v.SetFloat(f)
	default:
		return fmt.Errorf("backup format: unsupported type %s", v.Type())
	}
	return nil
}

func decodeFloat(data interface{}) (float64, error) {
	switch d := data.(type) {
	case json.Number:
		return d.Float64()
	case string:
		switch d {
		case "NaN":
			return math.NaN(), nil
		case "Infinity":
			return math.Inf(1), nil
		case "-Infinity":
			return math.Inf(-1), nil
		}
	}
	return 0, fmt.Errorf("want a number, got %v", data)
}

// decodeTime reads epoch seconds (to the millisecond, as written) or an ISO 8601 string
func decodeTime(data interface{}) (time.Time, error) {
	switch d := data.(type) {
	case json.Number:
		f, ok := new(big.Float).SetString(d.String())
		if !ok {
			return time.Time{}, fmt.Errorf("backup format: %q is not a timestamp", d.String())
		}
		ms, _ := f.Mul(f, millisPerSec).Int64()
		return time.Unix(0, ms*int64(time.Millisecond)).UTC(), nil
	case string:
		return time.Parse(time.RFC3339Nano, d)
	}
	return time.Time{}, fmt.Errorf("backup format: want a timestamp, got %T", data)
}
