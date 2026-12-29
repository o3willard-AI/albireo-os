package main

// The first-boot stage: provd, the post-install provisioning daemon.
//
// provd serves gRPC on the Unix socket in provd/internal/consts
// (/run/gdm3/home/gnome-initial-setup/desktop-provision/init.socket) and its
// services are the ones in provd/protos: user.UserService (CreateUser,
// ValidateUsername), locale.LocaleService (SetLocale, GetLocale) and
// timezone.TimezoneService (SetTimezone, GetTimezone). This client drives those
// three, which is what the product's first-boot pages need (account, language,
// timezone); the remaining provd services (accessibility, privacy, telemetry,
// gdm, ubuntu-pro) belong to later first-boot work.
//
// The messages are sent with a codec over the wire format in protowire.go rather
// than with generated protobuf types: see docs/installer-client.md for why (no
// protoc at build time, and the messages are three strings and a bool).

import (
	"context"
	"fmt"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/encoding"
)

// provdCodec marshals the plain structs in this file. gRPC's default codec wants
// generated protobuf messages; this one replaces it for the calls below.
type provdCodec struct{}

func (provdCodec) Name() string { return "proto" }

func (provdCodec) Marshal(v any) ([]byte, error) {
	switch message := v.(type) {
	case *createUserRequest:
		user := &protoWriter{}
		user.String(1, message.User.RealName)
		user.String(2, message.User.Hostname)
		user.String(3, message.User.Username)
		user.String(4, message.User.Password)
		user.Bool(5, message.User.AutoLogin)
		request := &protoWriter{}
		request.Message(1, user.Bytes())
		request.Bool(2, message.IsAdmin)
		return request.Bytes(), nil
	case *validateUsernameRequest:
		request := &protoWriter{}
		request.String(1, message.Username)
		return request.Bytes(), nil
	case *setLocaleRequest:
		request := &protoWriter{}
		request.String(1, message.Locale)
		return request.Bytes(), nil
	case *getLocaleRequest:
		return nil, nil
	case *setTimezoneRequest:
		request := &protoWriter{}
		request.String(1, message.Timezone)
		return request.Bytes(), nil
	case *getTimezoneRequest:
		return nil, nil
	case *emptyRequest:
		return nil, nil
	case *validateUsernameResponse:
		// Server-side, for the stand-in provd the tests run.
		response := &protoWriter{}
		response.Enum(1, message.UsernameValidation)
		return response.Bytes(), nil
	case *getLocaleResponse:
		response := &protoWriter{}
		response.String(1, message.Locale)
		return response.Bytes(), nil
	case *getTimezoneResponse:
		response := &protoWriter{}
		response.String(1, message.Timezone)
		return response.Bytes(), nil
	}
	return nil, fmt.Errorf("provdCodec: cannot marshal %T", v)
}

func (provdCodec) Unmarshal(data []byte, v any) error {
	reader := &protoReader{buf: data}
	switch message := v.(type) {
	case *validateUsernameResponse:
		value, err := reader.enumField(1)
		if err != nil {
			return err
		}
		message.UsernameValidation = value
		return nil
	case *getLocaleResponse:
		value, err := reader.stringField(1)
		if err != nil {
			return err
		}
		message.Locale = value
		return nil
	case *getTimezoneResponse:
		value, err := reader.stringField(1)
		if err != nil {
			return err
		}
		message.Timezone = value
		return nil
	case *createUserRequest:
		return unmarshalCreateUserRequest(data, message)
	case *validateUsernameRequest:
		return unmarshalValidateUsernameRequest(data, message)
	case *setLocaleRequest:
		return unmarshalSetLocaleRequest(data, message)
	case *getLocaleRequest:
		return nil
	case *setTimezoneRequest:
		return unmarshalSetTimezoneRequest(data, message)
	case *getTimezoneRequest:
		return nil
	case *emptyRequest:
		return nil
	}
	return fmt.Errorf("provdCodec: cannot unmarshal into %T", v)
}

// provdUser mirrors the User message in provd/protos/user.proto.
type provdUser struct {
	RealName  string
	Hostname  string
	Username  string
	Password  string
	AutoLogin bool
}

type createUserRequest struct {
	User    provdUser
	IsAdmin bool
}

type validateUsernameRequest struct{ Username string }

type validateUsernameResponse struct{ UsernameValidation int }

// UsernameValidation values, from the enum in provd/protos/user.proto.
const (
	provdUsernameOK = iota
	provdUsernameAlreadyInUse
	provdUsernameSystemReserved
	provdUsernameInvalidChars
	provdUsernameTooLong
	provdUsernameEmpty
)

var provdUsernameVerdicts = map[int]string{
	provdUsernameOK:             "OK",
	provdUsernameAlreadyInUse:   "ALREADY_IN_USE",
	provdUsernameSystemReserved: "SYSTEM_RESERVED",
	provdUsernameInvalidChars:   "INVALID_CHARS",
	provdUsernameTooLong:        "TOO_LONG",
	provdUsernameEmpty:          "EMPTY",
}

type setLocaleRequest struct{ Locale string }
type getLocaleRequest struct{}
type getLocaleResponse struct{ Locale string }
type setTimezoneRequest struct{ Timezone string }
type getTimezoneRequest struct{}
type getTimezoneResponse struct{ Timezone string }
type emptyRequest struct{}

// Provd is the first-boot client. It is built lazily so the install stage works
// on a machine where provd is not installed at all (the live installer).
type Provd struct {
	socket string
	conn   *grpc.ClientConn
}

func NewProvd(socketPath string) *Provd { return &Provd{socket: socketPath} }

func (p *Provd) Socket() string { return p.socket }

func (p *Provd) dial(ctx context.Context) (*grpc.ClientConn, error) {
	if p.conn != nil {
		return p.conn, nil
	}
	// A Unix socket target: gRPC's "unix://" scheme with the absolute path.
	target := "unix://" + p.socket
	conn, err := grpc.NewClient(target,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.ForceCodec(provdCodec{})),
	)
	if err != nil {
		return nil, fmt.Errorf("provd: dial %s: %w", p.socket, err)
	}
	p.conn = conn
	_ = ctx
	return conn, nil
}

func (p *Provd) Close() {
	if p.conn != nil {
		_ = p.conn.Close()
		p.conn = nil
	}
}

func (p *Provd) call(ctx context.Context, method string, request, response any) error {
	conn, err := p.dial(ctx)
	if err != nil {
		return err
	}
	callCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := conn.Invoke(callCtx, method, request, response); err != nil {
		return &ProvdError{Socket: p.socket, Method: method, Err: err}
	}
	return nil
}

// ProvdError keeps the gRPC failure together with which provd method failed.
type ProvdError struct {
	Socket string
	Method string
	Err    error
}

func (e *ProvdError) Error() string {
	return fmt.Sprintf("provd %s on %s: %v", e.Method, e.Socket, e.Err)
}

func (e *ProvdError) Unwrap() error { return e.Err }

// CreateUser is user.UserService/CreateUser.
func (p *Provd) CreateUser(ctx context.Context, user provdUser, isAdmin bool) error {
	return p.call(ctx, "/user.UserService/CreateUser", &createUserRequest{User: user, IsAdmin: isAdmin}, &emptyRequest{})
}

// ValidateUsername is user.UserService/ValidateUsername.
func (p *Provd) ValidateUsername(ctx context.Context, username string) (string, error) {
	response := &validateUsernameResponse{}
	if err := p.call(ctx, "/user.UserService/ValidateUsername", &validateUsernameRequest{Username: username}, response); err != nil {
		return "", err
	}
	if verdict, ok := provdUsernameVerdicts[response.UsernameValidation]; ok {
		return verdict, nil
	}
	return fmt.Sprintf("UNKNOWN(%d)", response.UsernameValidation), nil
}

// SetLocale is locale.LocaleService/SetLocale.
func (p *Provd) SetLocale(ctx context.Context, locale string) error {
	return p.call(ctx, "/locale.LocaleService/SetLocale", &setLocaleRequest{Locale: locale}, &emptyRequest{})
}

// Locale is locale.LocaleService/GetLocale.
func (p *Provd) Locale(ctx context.Context) (string, error) {
	response := &getLocaleResponse{}
	if err := p.call(ctx, "/locale.LocaleService/GetLocale", &getLocaleRequest{}, response); err != nil {
		return "", err
	}
	return response.Locale, nil
}

// SetTimezone is timezone.TimezoneService/SetTimezone.
func (p *Provd) SetTimezone(ctx context.Context, timezone string) error {
	return p.call(ctx, "/timezone.TimezoneService/SetTimezone", &setTimezoneRequest{Timezone: timezone}, &emptyRequest{})
}

// Timezone is timezone.TimezoneService/GetTimezone.
func (p *Provd) Timezone(ctx context.Context) (string, error) {
	response := &getTimezoneResponse{}
	if err := p.call(ctx, "/timezone.TimezoneService/GetTimezone", &getTimezoneRequest{}, response); err != nil {
		return "", err
	}
	return response.Timezone, nil
}

// Reachable reports whether provd answers. GetLocale is the cheapest call that
// proves the whole path (socket, gRPC handshake, service registered).
func (p *Provd) Reachable(ctx context.Context) error {
	_, err := p.Locale(ctx)
	return err
}

var _ = encoding.Codec(provdCodec{})

// trimToUpper is used by the first-boot form handling to normalise verdicts.
func trimToUpper(value string) string { return strings.ToUpper(strings.TrimSpace(value)) }
