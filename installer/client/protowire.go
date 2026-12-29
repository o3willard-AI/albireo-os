package main

// Just enough protobuf wire format for the provd messages this client sends and
// receives, so the client needs no generated code and no protoc at build time.
//
// The provd API is gRPC (provd/protos/*.proto, served by
// provd/internal/daemon over the Unix socket in provd/internal/consts). Its
// messages are small and flat: strings, one bool, one enum. Encoding those by
// hand is less machinery than carrying generated descriptors, and the tests
// pin the bytes against the .proto field numbers.

import (
	"errors"
	"fmt"
)

const (
	wireVarint  = 0
	wireFixed64 = 1
	wireBytes   = 2
	wireFixed32 = 5
)

// protoWriter builds a protobuf message field by field.
type protoWriter struct{ buf []byte }

func (w *protoWriter) tag(field int, wire int) {
	w.varint(uint64(field)<<3 | uint64(wire))
}

func (w *protoWriter) varint(value uint64) {
	for value >= 0x80 {
		w.buf = append(w.buf, byte(value)|0x80)
		value >>= 7
	}
	w.buf = append(w.buf, byte(value))
}

// String writes a length-delimited string field.
func (w *protoWriter) String(field int, value string) {
	if value == "" {
		return
	}
	w.tag(field, wireBytes)
	w.varint(uint64(len(value)))
	w.buf = append(w.buf, value...)
}

// Bool writes a bool field (proto3 omits the default value on the wire).
func (w *protoWriter) Bool(field int, value bool) {
	if !value {
		return
	}
	w.tag(field, wireVarint)
	w.varint(1)
}

// Enum writes an enum field (proto3 omits zero).
func (w *protoWriter) Enum(field int, value int) {
	if value == 0 {
		return
	}
	w.tag(field, wireVarint)
	w.varint(uint64(value))
}

// Message writes an embedded message field.
func (w *protoWriter) Message(field int, body []byte) {
	if len(body) == 0 {
		return
	}
	w.tag(field, wireBytes)
	w.varint(uint64(len(body)))
	w.buf = append(w.buf, body...)
}

func (w *protoWriter) Bytes() []byte { return w.buf }

// protoReader reads the fields a caller asks for and skips the rest, so a newer
// provd answering with extra fields cannot break the client.
type protoReader struct {
	buf []byte
	pos int
}

var errProtoMalformed = errors.New("malformed protobuf message")

func (r *protoReader) next() (field int, wire int, value []byte, varint uint64, err error) {
	if r.pos >= len(r.buf) {
		return 0, 0, nil, 0, errProtoMalformed
	}
	key, err := r.readVarint()
	if err != nil {
		return 0, 0, nil, 0, err
	}
	field, wire = int(key>>3), int(key&7)
	switch wire {
	case wireVarint:
		varint, err = r.readVarint()
		return field, wire, nil, varint, err
	case wireBytes:
		length, err := r.readVarint()
		if err != nil {
			return 0, 0, nil, 0, err
		}
		if r.pos+int(length) > len(r.buf) {
			return 0, 0, nil, 0, errProtoMalformed
		}
		value = r.buf[r.pos : r.pos+int(length)]
		r.pos += int(length)
		return field, wire, value, 0, nil
	case wireFixed32:
		if r.pos+4 > len(r.buf) {
			return 0, 0, nil, 0, errProtoMalformed
		}
		r.pos += 4
		return field, wire, nil, 0, nil
	case wireFixed64:
		if r.pos+8 > len(r.buf) {
			return 0, 0, nil, 0, errProtoMalformed
		}
		r.pos += 8
		return field, wire, nil, 0, nil
	}
	return 0, 0, nil, 0, fmt.Errorf("%w: unknown wire type %d", errProtoMalformed, wire)
}

func (r *protoReader) readVarint() (uint64, error) {
	var value uint64
	shift := uint(0)
	for {
		if r.pos >= len(r.buf) {
			return 0, errProtoMalformed
		}
		b := r.buf[r.pos]
		r.pos++
		value |= uint64(b&0x7f) << shift
		if b&0x80 == 0 {
			return value, nil
		}
		shift += 7
		if shift > 63 {
			return 0, errProtoMalformed
		}
	}
}

// done reports whether every field has been read.
func (r *protoReader) done() bool { return r.pos >= len(r.buf) }

// stringField returns the first length-delimited field with this number.
func (r *protoReader) stringField(field int) (string, error) {
	saved := r.pos
	r.pos = 0
	defer func() { r.pos = saved }()
	for !r.done() {
		got, wire, value, _, err := r.next()
		if err != nil {
			return "", err
		}
		if got == field && wire == wireBytes {
			return string(value), nil
		}
	}
	return "", nil
}

// enumField returns the first varint field with this number.
func (r *protoReader) enumField(field int) (int, error) {
	saved := r.pos
	r.pos = 0
	defer func() { r.pos = saved }()
	for !r.done() {
		got, wire, _, varint, err := r.next()
		if err != nil {
			return 0, err
		}
		if got == field && wire == wireVarint {
			return int(varint), nil
		}
	}
	return 0, nil
}

// ---- request decoding ------------------------------------------------------
//
// The client only ever marshals requests, but the codec is symmetric on purpose:
// the tests run a stand-in provd with the same codec, and a codec that could not
// read back what it writes would make that stand-in a fiction.

// unmarshalCreateUserRequest reads CreateUserRequest (user=1, is_admin=2).
func unmarshalCreateUserRequest(data []byte, out *createUserRequest) error {
	reader := &protoReader{buf: data}
	for !reader.done() {
		field, wire, value, varint, err := reader.next()
		if err != nil {
			return err
		}
		switch {
		case field == 1 && wire == wireBytes:
			if err := unmarshalProvdUser(value, &out.User); err != nil {
				return err
			}
		case field == 2 && wire == wireVarint:
			out.IsAdmin = varint != 0
		}
	}
	return nil
}

// unmarshalProvdUser reads the User message in provd/protos/user.proto.
func unmarshalProvdUser(data []byte, out *provdUser) error {
	reader := &protoReader{buf: data}
	for !reader.done() {
		field, wire, value, varint, err := reader.next()
		if err != nil {
			return err
		}
		if wire == wireBytes {
			switch field {
			case 1:
				out.RealName = string(value)
			case 2:
				out.Hostname = string(value)
			case 3:
				out.Username = string(value)
			case 4:
				out.Password = string(value)
			}
			continue
		}
		if wire == wireVarint && field == 5 {
			out.AutoLogin = varint != 0
		}
	}
	return nil
}

func unmarshalValidateUsernameRequest(data []byte, out *validateUsernameRequest) error {
	reader := &protoReader{buf: data}
	for !reader.done() {
		field, wire, value, _, err := reader.next()
		if err != nil {
			return err
		}
		if field == 1 && wire == wireBytes {
			out.Username = string(value)
		}
	}
	return nil
}

func unmarshalSetLocaleRequest(data []byte, out *setLocaleRequest) error {
	reader := &protoReader{buf: data}
	for !reader.done() {
		field, wire, value, _, err := reader.next()
		if err != nil {
			return err
		}
		if field == 1 && wire == wireBytes {
			out.Locale = string(value)
		}
	}
	return nil
}

func unmarshalSetTimezoneRequest(data []byte, out *setTimezoneRequest) error {
	reader := &protoReader{buf: data}
	for !reader.done() {
		field, wire, value, _, err := reader.next()
		if err != nil {
			return err
		}
		if field == 1 && wire == wireBytes {
			out.Timezone = string(value)
		}
	}
	return nil
}
