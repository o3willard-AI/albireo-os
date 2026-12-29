package main

// The field numbers here come from provd/protos/user.proto, locale.proto and
// timezone.proto: user=1, hostname=2, username=3, password=4, auto_login=5 in
// User; user=1, is_admin=2 in CreateUserRequest; locale=1; timezone=1. The test
// pins the bytes so a typo in a field number cannot silently produce a request
// provd reads as empty.

import (
	"bytes"
	"testing"
)

func TestCreateUserRequestWireFormat(t *testing.T) {
	request := &createUserRequest{
		User:    provdUser{RealName: "Albireo User", Hostname: "albireo", Username: "albireo", Password: "pw", AutoLogin: true},
		IsAdmin: true,
	}
	got, err := provdCodec{}.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{
		0x0a, 0x26, // field 1 (user), length 0x26 = 38
		0x0a, 0x0c, 'A', 'l', 'b', 'i', 'r', 'e', 'o', ' ', 'U', 's', 'e', 'r', // real_name
		0x12, 0x07, 'a', 'l', 'b', 'i', 'r', 'e', 'o', // hostname
		0x1a, 0x07, 'a', 'l', 'b', 'i', 'r', 'e', 'o', // username
		0x22, 0x02, 'p', 'w', // password
		0x28, 0x01, // auto_login
		0x10, 0x01, // field 2 (is_admin)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("CreateUserRequest bytes = % x, want % x", got, want)
	}
}

func TestProto3DefaultsAreOmitted(t *testing.T) {
	// A false bool and a zero enum are proto3 defaults and must not appear: the
	// server treats a present-but-zero field the same, but the encoding has to
	// stay canonical for the byte comparison above to mean anything.
	request := &createUserRequest{User: provdUser{Username: "u"}}
	got, err := provdCodec{}.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	want := []byte{0x0a, 0x03, 0x1a, 0x01, 'u'}
	if !bytes.Equal(got, want) {
		t.Errorf("minimal CreateUserRequest = % x, want % x", got, want)
	}
}

func TestReadsStringAndEnumResponses(t *testing.T) {
	locale := &getLocaleResponse{}
	if err := (provdCodec{}).Unmarshal([]byte{0x0a, 0x05, 'e', 'n', '_', 'U', 'S'}, locale); err != nil {
		t.Fatal(err)
	}
	if locale.Locale != "en_US" {
		t.Errorf("locale = %q, want en_US", locale.Locale)
	}

	verdict := &validateUsernameResponse{}
	if err := (provdCodec{}).Unmarshal([]byte{0x08, 0x01}, verdict); err != nil {
		t.Fatal(err)
	}
	if verdict.UsernameValidation != provdUsernameAlreadyInUse {
		t.Errorf("verdict = %d, want %d", verdict.UsernameValidation, provdUsernameAlreadyInUse)
	}
}

func TestUnknownFieldsAreSkipped(t *testing.T) {
	// A newer provd may answer with fields this client does not know; it must
	// still read the locale out of the message.
	message := []byte{
		0x0a, 0x05, 'e', 'n', '_', 'U', 'S', // locale
		0x1a, 0x03, 'x', 'y', 'z', // field 3, a string this client does not know
		0x20, 0x2a, // field 4, a varint
	}
	locale := &getLocaleResponse{}
	if err := (provdCodec{}).Unmarshal(message, locale); err != nil {
		t.Fatalf("unmarshal with unknown fields: %v", err)
	}
	if locale.Locale != "en_US" {
		t.Errorf("locale = %q, want en_US", locale.Locale)
	}
}

func TestMalformedProtobufIsRejected(t *testing.T) {
	locale := &getLocaleResponse{}
	// 0x0a says "string, length 9" but only two bytes follow.
	if err := (provdCodec{}).Unmarshal([]byte{0x0a, 0x09, 'e', 'n'}, locale); err == nil {
		t.Error("a truncated message was accepted")
	}
}
