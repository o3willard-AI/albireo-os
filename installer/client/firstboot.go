package main

// The first-boot stage, driven by provd.
//
// The product's seven-step flow (docs/planning/milestone-5-installer.md) puts the
// LLM setup and its verification gate here; this slice carries the provd-driven
// system setup (account, language, timezone) and marks the LLM, speech,
// listening and permissions pages as belonging to later slices, exactly as the
// milestone doc scopes them. So the stage renders every step of the product flow
// and says plainly which ones are not built yet - it does not pretend to verify
// an LLM it has not been given.
//
// One design question this client does not answer by itself, and knowingly
// leaves visible: the install stage (subiquity) already creates the account,
// while provd's user service creates the desktop account in Ubuntu's own
// desktop flow. Driving both would create two accounts or collide. The client
// therefore asks provd to validate the username first and reports provd's own
// verdict, so the collision is a fact on screen rather than a surprise later.

import (
	"context"
	"fmt"
	"strings"
)

// firstBootStep is one step of the first-boot stage.
type firstBootStep struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Help    string `json:"help"`
	Backend string `json:"backend"` // "provd" or "later"
}

var firstBootSteps = []firstBootStep{
	{ID: "account", Title: "Account", Help: "The desktop account provd creates.", Backend: "provd"},
	{ID: "locale", Title: "Language", Help: "System language.", Backend: "provd"},
	{ID: "timezone", Title: "Time zone", Help: "System time zone.", Backend: "provd"},
	{ID: "llm", Title: "AI model", Help: "Choose local, cloud, or both.", Backend: "later"},
	{ID: "verify", Title: "Verify the model", Help: "The install-time verification gate.", Backend: "later"},
	{ID: "speech", Title: "Speech", Help: "Voice output.", Backend: "later"},
	{ID: "listening", Title: "Listening", Help: "Voice input.", Backend: "later"},
	{ID: "permissions", Title: "Permissions", Help: "Review what the AI may do.", Backend: "later"},
	{ID: "finish", Title: "Finish", Help: "Done.", Backend: "provd"},
}

// FirstBoot holds the first-boot client state.
type FirstBoot struct {
	provd       *Provd
	log         *EventLog
	done        map[string]bool
	account     map[string]any
	lastVerdict string
}

func NewFirstBoot(provd *Provd, log *EventLog) *FirstBoot {
	return &FirstBoot{provd: provd, log: log, done: map[string]bool{}, account: map[string]any{}}
}

// ViewFirstBoot returns the stage's steps with what is known about each.
func (fb *FirstBoot) View(ctx context.Context) ([]map[string]any, bool) {
	reachable := fb.provd.Reachable(ctx) == nil
	out := []map[string]any{}
	for _, step := range firstBootSteps {
		entry := map[string]any{
			"id": step.ID, "title": step.Title, "help": step.Help,
			"backend": step.Backend, "done": fb.done[step.ID],
			"available": reachable || step.Backend == "later",
			"current":   map[string]any{},
		}
		switch step.ID {
		case "account":
			entry["current"] = fb.account
		case "locale":
			if reachable {
				if locale, err := fb.provd.Locale(ctx); err == nil {
					entry["current"] = map[string]any{"locale": locale}
				}
			}
		case "timezone":
			if reachable {
				if timezone, err := fb.provd.Timezone(ctx); err == nil {
					entry["current"] = map[string]any{"timezone": timezone}
				}
			}
		}
		if fb.lastVerdict != "" && step.ID == "account" {
			entry["verdict"] = fb.lastVerdict
		}
		out = append(out, entry)
	}
	return out, reachable
}

// ApplyFirstBoot performs one first-boot step.
func (fb *FirstBoot) ApplyFirstBoot(ctx context.Context, stepID string, fields map[string]any) error {
	field := func(name string) string {
		if value, ok := fields[name].(string); ok {
			return strings.TrimSpace(value)
		}
		return ""
	}

	switch stepID {
	case "account":
		username := field("username")
		if username == "" {
			return fmt.Errorf("username is required")
		}
		verdict, err := fb.provd.ValidateUsername(ctx, username)
		if err != nil {
			return err
		}
		fb.lastVerdict = verdict
		if verdict != "OK" {
			return fmt.Errorf("provd rejects the username %q: %s", username, verdict)
		}
		password := field("password")
		if password == "" {
			return fmt.Errorf("a password is required")
		}
		isAdmin, _ := fields["is_admin"].(bool)
		user := provdUser{
			RealName:  firstNonEmpty(field("realname"), username),
			Hostname:  firstNonEmpty(field("hostname"), "albireo"),
			Username:  username,
			Password:  password,
			AutoLogin: false,
		}
		if autoLogin, ok := fields["auto_login"].(bool); ok {
			user.AutoLogin = autoLogin
		}
		if err := fb.provd.CreateUser(ctx, user, isAdmin); err != nil {
			return err
		}
		fb.account = map[string]any{"username": username, "hostname": user.Hostname, "realname": user.RealName}
	case "locale":
		locale := field("locale")
		if locale == "" {
			return fmt.Errorf("locale is required")
		}
		if err := fb.provd.SetLocale(ctx, locale); err != nil {
			return err
		}
		// Read it back: provd's SetLocale goes to org.freedesktop.locale1, and the
		// read-back is the proof it took.
		saved, err := fb.provd.Locale(ctx)
		if err != nil {
			return err
		}
		if saved != locale {
			return fmt.Errorf("provd reported locale %q after setting %q", saved, locale)
		}
	case "timezone":
		timezone := field("timezone")
		if timezone == "" {
			return fmt.Errorf("timezone is required")
		}
		if err := fb.provd.SetTimezone(ctx, timezone); err != nil {
			return err
		}
		saved, err := fb.provd.Timezone(ctx)
		if err != nil {
			return err
		}
		if saved != timezone {
			return fmt.Errorf("provd reported timezone %q after setting %q", saved, timezone)
		}
	case "llm", "verify", "speech", "listening", "permissions":
		return fmt.Errorf("%s belongs to a later slice (docs/planning/milestone-5-installer.md)", stepID)
	case "finish":
		// Nothing to do: the first-boot stage has no destructive final action.
	default:
		return fmt.Errorf("unknown first-boot step %q", stepID)
	}

	fb.done[stepID] = true
	fb.log.Add("firstboot."+stepID, summarize(fields))
	return nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
