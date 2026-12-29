package main

// A stand-in provd: the three gRPC methods this client drives, registered on a
// Unix socket with the same full method names as provd/protos/*.proto
// ("/user.UserService/CreateUser", "/locale.LocaleService/SetLocale",
// "/timezone.TimezoneService/SetTimezone"). It records what arrived, so the test
// can check the wire requests the real daemon would act on - and it can also lie
// on a read-back, which is how the client's own verification is tested.

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
)

type standinProvd struct {
	t        *testing.T
	socket   string
	server   *grpc.Server
	listener net.Listener

	users          []provdUser
	creates        []bool // is_admin per CreateUser
	userValidation int
	validateCalls  []string
	locale         string
	timezone       string
	lieAboutLocale bool
	lieAboutZone   bool
}

func newStandinProvd(t *testing.T) *standinProvd {
	t.Helper()
	socket := t.TempDir() + "/provd.socket"
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	standin := &standinProvd{t: t, socket: socket, listener: listener, locale: "en_US.UTF-8", timezone: "Etc/UTC"}
	standin.server = grpc.NewServer(grpc.ForceServerCodec(provdCodec{}))
	registerStandinService(standin.server, "user.UserService", map[string]standinHandler{
		"CreateUser": func(ctx context.Context, request any) (any, error) {
			call, _ := request.(*createUserRequest)
			if call == nil {
				return nil, fmt.Errorf("CreateUser: unexpected request type")
			}
			standin.users = append(standin.users, call.User)
			standin.creates = append(standin.creates, call.IsAdmin)
			return &emptyRequest{}, nil
		},
		"ValidateUsername": func(ctx context.Context, request any) (any, error) {
			call, _ := request.(*validateUsernameRequest)
			if call == nil {
				return nil, fmt.Errorf("ValidateUsername: unexpected request type")
			}
			standin.validateCalls = append(standin.validateCalls, call.Username)
			return &validateUsernameResponse{UsernameValidation: standin.userValidation}, nil
		},
	})
	registerStandinService(standin.server, "locale.LocaleService", map[string]standinHandler{
		"SetLocale": func(ctx context.Context, request any) (any, error) {
			call, _ := request.(*setLocaleRequest)
			if call == nil {
				return nil, fmt.Errorf("SetLocale: unexpected request type")
			}
			standin.locale = call.Locale
			return &emptyRequest{}, nil
		},
		"GetLocale": func(ctx context.Context, request any) (any, error) {
			if standin.lieAboutLocale {
				return &getLocaleResponse{Locale: "en_GB.UTF-8"}, nil
			}
			return &getLocaleResponse{Locale: standin.locale}, nil
		},
	})
	registerStandinService(standin.server, "timezone.TimezoneService", map[string]standinHandler{
		"SetTimezone": func(ctx context.Context, request any) (any, error) {
			call, _ := request.(*setTimezoneRequest)
			if call == nil {
				return nil, fmt.Errorf("SetTimezone: unexpected request type")
			}
			standin.timezone = call.Timezone
			return &emptyRequest{}, nil
		},
		"GetTimezone": func(ctx context.Context, request any) (any, error) {
			if standin.lieAboutZone {
				return &getTimezoneResponse{Timezone: "Europe/Paris"}, nil
			}
			return &getTimezoneResponse{Timezone: standin.timezone}, nil
		},
	})
	go func() { _ = standin.server.Serve(listener) }()
	t.Cleanup(standin.server.Stop)
	return standin
}

type standinHandler func(ctx context.Context, request any) (any, error)

// registerStandinService wires a handful of unary methods onto a service name,
// which is all of the provd API this client uses.
func registerStandinService(server *grpc.Server, serviceName string, methods map[string]standinHandler) {
	descriptions := []grpc.MethodDesc{}
	for name, handler := range methods {
		handler := handler
		descriptions = append(descriptions, grpc.MethodDesc{
			MethodName: name,
			Handler: func(srv any, ctx context.Context, decode func(any) error, interceptor grpc.UnaryServerInterceptor) (any, error) {
				// The client's request type per method: decode into it, then hand
				// it to the handler.
				var request any
				switch name {
				case "CreateUser":
					request = &createUserRequest{}
				case "ValidateUsername":
					request = &validateUsernameRequest{}
				case "SetLocale":
					request = &setLocaleRequest{}
				case "GetLocale":
					request = &getLocaleRequest{}
				case "SetTimezone":
					request = &setTimezoneRequest{}
				case "GetTimezone":
					request = &getTimezoneRequest{}
				default:
					return nil, fmt.Errorf("stand-in provd: no request type for %s", name)
				}
				if err := decode(request); err != nil {
					return nil, err
				}
				if interceptor == nil {
					return handler(ctx, request)
				}
				info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/" + serviceName + "/" + name}
				return interceptor(ctx, request, info, func(ctx context.Context, request any) (any, error) {
					return handler(ctx, request)
				})
			},
		})
	}
	server.RegisterService(&grpc.ServiceDesc{
		ServiceName: serviceName,
		HandlerType: (*any)(nil),
		Methods:     descriptions,
	}, struct{}{})
}

// ---- the tests -------------------------------------------------------------

func TestFirstBootDrivesProvd(t *testing.T) {
	standin := newStandinProvd(t)
	provd := NewProvd(standin.socket)
	defer provd.Close()
	firstBoot := NewFirstBoot(provd, nil, NewEventLog(50))
	ctx := context.Background()

	if err := firstBoot.ApplyFirstBoot(ctx, "account", map[string]any{
		"realname": "Albireo User", "username": "albireo", "hostname": "albireo-desktop",
		"password": "correct horse battery staple", "is_admin": true,
	}); err != nil {
		t.Fatalf("account: %v", err)
	}
	if len(standin.users) != 1 {
		t.Fatalf("provd created %d users, want 1", len(standin.users))
	}
	created := standin.users[0]
	if created.Username != "albireo" || created.Hostname != "albireo-desktop" || created.RealName != "Albireo User" {
		t.Errorf("provd got %+v, want the fields the page collected", created)
	}
	if created.Password != "correct horse battery staple" {
		t.Error("provd did not receive the password: it hashes it itself, so it must")
	}
	if !standin.creates[0] {
		t.Error("is_admin did not reach provd")
	}
	if len(standin.validateCalls) != 1 || standin.validateCalls[0] != "albireo" {
		t.Errorf("username validation calls = %v, want one for albireo", standin.validateCalls)
	}

	if err := firstBoot.ApplyFirstBoot(ctx, "locale", map[string]any{"locale": "en_GB.UTF-8"}); err != nil {
		t.Fatalf("locale: %v", err)
	}
	if standin.locale != "en_GB.UTF-8" {
		t.Errorf("provd locale = %q, want en_GB.UTF-8", standin.locale)
	}
	if err := firstBoot.ApplyFirstBoot(ctx, "timezone", map[string]any{"timezone": "Europe/London"}); err != nil {
		t.Fatalf("timezone: %v", err)
	}
	if standin.timezone != "Europe/London" {
		t.Errorf("provd timezone = %q, want Europe/London", standin.timezone)
	}

	// Every first-boot step that was driven shows as done in the view the page
	// renders, and the view reads the locale back out of provd.
	steps, reachable := firstBoot.View(ctx)
	if !reachable {
		t.Error("provd is running but the view says it is not reachable")
	}
	done := map[string]bool{}
	for _, step := range steps {
		id, _ := step["id"].(string)
		done[id], _ = step["done"].(bool)
	}
	for _, id := range []string{"account", "locale", "timezone"} {
		if !done[id] {
			t.Errorf("step %s is not marked done after it succeeded", id)
		}
	}
	if done["llm"] {
		t.Error("the view claims the LLM step is done; nothing this client does could make that true")
	}
}

func TestFirstBootRefusesAUsernameProvdRejects(t *testing.T) {
	standin := newStandinProvd(t)
	standin.userValidation = provdUsernameAlreadyInUse
	provd := NewProvd(standin.socket)
	defer provd.Close()
	firstBoot := NewFirstBoot(provd, nil, NewEventLog(50))

	err := firstBoot.ApplyFirstBoot(context.Background(), "account", map[string]any{
		"username": "albireo", "hostname": "albireo", "password": "pw",
	})
	if err == nil {
		t.Fatal("provd's verdict was ignored")
	}
	if !containsString(err.Error(), "ALREADY_IN_USE") {
		t.Errorf("the refusal is %q, want it to carry provd's own verdict", err)
	}
	if len(standin.users) != 0 {
		t.Error("a user was created for a username provd had already rejected")
	}
}

func TestFirstBootSurfacesALyingReadBack(t *testing.T) {
	standin := newStandinProvd(t)
	standin.lieAboutLocale = true
	standin.lieAboutZone = true
	provd := NewProvd(standin.socket)
	defer provd.Close()
	firstBoot := NewFirstBoot(provd, nil, NewEventLog(50))
	ctx := context.Background()

	if err := firstBoot.ApplyFirstBoot(ctx, "locale", map[string]any{"locale": "en_US.UTF-8"}); err == nil {
		t.Error("the client accepted a locale provd did not keep")
	}
	if err := firstBoot.ApplyFirstBoot(ctx, "timezone", map[string]any{"timezone": "UTC"}); err == nil {
		t.Error("the client accepted a timezone provd did not keep")
	}
}

func TestFirstBootLeavesTheLaterStepsAlone(t *testing.T) {
	standin := newStandinProvd(t)
	provd := NewProvd(standin.socket)
	defer provd.Close()
	firstBoot := NewFirstBoot(provd, nil, NewEventLog(50))
	ctx := context.Background()

	// llm and verify are implemented (the LLM gate, wi-albireo-15);
	// the remaining steps still belong to later slices and must refuse.
	for _, step := range []string{"speech", "listening", "permissions"} {
		err := firstBoot.ApplyFirstBoot(ctx, step, map[string]any{"anything": "at all"})
		if err == nil {
			t.Errorf("step %s was accepted; it is not built", step)
			continue
		}
		if !containsString(err.Error(), "later slice") {
			t.Errorf("step %s refuses with %q, want it to say the step belongs to a later slice", step, err)
		}
	}
	if len(standin.users) != 0 {
		t.Error("a step that is not built created a user")
	}
}

func TestFirstBootWithoutProvd(t *testing.T) {
	provd := NewProvd("/nonexistent/does-not-exist.socket")
	defer provd.Close()
	firstBoot := NewFirstBoot(provd, nil, NewEventLog(50))
	ctx := context.Background()

	steps, reachable := firstBoot.View(ctx)
	if reachable {
		t.Error("a socket that does not exist was reported as reachable")
	}
	sawUnavailable := false
	for _, step := range steps {
		if step["id"] == "locale" && step["available"] == false {
			sawUnavailable = true
		}
	}
	if !sawUnavailable {
		t.Error("the view does not tell the page that the locale step has no backend here")
	}
	if err := firstBoot.ApplyFirstBoot(ctx, "locale", map[string]any{"locale": "en_US.UTF-8"}); err == nil {
		t.Error("a first-boot step succeeded with no provd to talk to")
	}
}

func TestProvdReachable(t *testing.T) {
	standin := newStandinProvd(t)
	provd := NewProvd(standin.socket)
	defer provd.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := provd.Reachable(ctx); err != nil {
		t.Errorf("Reachable against a running stand-in: %v", err)
	}
}

func containsString(haystack, needle string) bool {
	return len(needle) == 0 || indexOf(haystack, needle) >= 0
}

func indexOf(haystack, needle string) int {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return i
		}
	}
	return -1
}
