package web

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// Free-text fields must opt out of browser autofill. Otherwise password
// managers and address autofill treat them as login fields and offer the
// signed-in username.
var inputTagPattern = regexp.MustCompile(`<input\b[^>]*>`)

// fieldTagPattern matches every text-entry control. Checkboxes, radios, hidden
// inputs, file pickers and sliders are never autofilled.
var (
	fieldTagPattern         = regexp.MustCompile(`<(?:input|textarea)\b[^>]*>`)
	exemptFromAutofillCheck = regexp.MustCompile(`type="(?:checkbox|radio|hidden|file|range)"`)
	autocompleteAttrPattern = regexp.MustCompile(`autocomplete="([^"]*)"`)
	idAttrPattern           = regexp.MustCompile(`\bid="([^"]*)"`)
	nameAttrPattern         = regexp.MustCompile(`\bname="([^"]*)"`)
)

// managerIgnoreOptOuts are the attributes that make 1Password, LastPass and
// Bitwarden leave a field alone. autocomplete="off" alone does not suppress
// their heuristics — a manager that sees a password field in the same form
// offers the signed-in username into the first text field anyway — so every
// autocomplete="off" field carries all four. Password hint tokens
// (current-password/new-password) are the opposite: exactly what makes a
// manager offer, and leave, a saved password in the box, so only allowlisted
// real credential fields may carry them. Secrets (provider credentials, API
// keys, webhook auth headers) are masked type="password" fields but must use
// autocomplete="off" plus these opt-outs, never a hint token.
var managerIgnoreOptOuts = []string{
	"data-1p-ignore", `data-lpignore="true"`, "data-bwignore", `data-form-type="other"`,
}

// credentialFieldTokens allowlists the id-bearing fields that are genuine
// Tiller credential prompts, keyed by id with the only hint token each may
// carry. Adding a new login-style field requires adding it here on purpose.
// The id-less credential fields are the login, setup, verify and reset forms,
// which all use name="password" (login/platform are current-password;
// setup/verify/reset are new-password), plus the setup form's
// name="confirm" new-password confirmation.
var credentialFieldTokens = map[string]string{
	"account-current-password":        "current-password",
	"account-delete-confirm-password": "current-password",
	"account-delete-password":         "current-password",
	"account-email-password":          "current-password",
	"account-google-link-password":    "current-password",
	"account-new-password":            "new-password",
}

func hasManagerIgnoreOptOuts(tag string) bool {
	for _, optOut := range managerIgnoreOptOuts {
		if !strings.Contains(tag, optOut) {
			return false
		}
	}
	return true
}

func attrValue(pattern *regexp.Regexp, tag string) string {
	m := pattern.FindStringSubmatch(tag)
	if m == nil {
		return ""
	}
	return m[1]
}

func isAllowedCredentialField(tag, token string) bool {
	if id := attrValue(idAttrPattern, tag); id != "" {
		return credentialFieldTokens[id] == token
	}
	switch attrValue(nameAttrPattern, tag) {
	case "password":
		return true
	case "confirm":
		return token == "new-password"
	}
	return false
}

func TestFreeTextFieldsDisableAutofill(t *testing.T) {
	t.Parallel()
	for _, name := range []string{
		"assets/index.html", "assets/app.js", "assets/analytics-frame.html",
		"assets/live.js", "assets/live-requests.js", "assets/activity-graph.js",
	} {
		body, err := fs.ReadFile(files, name)
		if err != nil {
			t.Fatal(err)
		}
		for _, tag := range fieldTagPattern.FindAllString(string(body), -1) {
			if exemptFromAutofillCheck.MatchString(tag) {
				continue
			}
			m := autocompleteAttrPattern.FindStringSubmatch(tag)
			if m == nil {
				t.Errorf("%s: field has no autocomplete attribute: %s", name, tag)
				continue
			}
			switch token := m[1]; token {
			case "off":
				if !hasManagerIgnoreOptOuts(tag) {
					t.Errorf("%s: field with autocomplete=off must carry every password-manager opt-out (%s): %s", name, strings.Join(managerIgnoreOptOuts, ", "), tag)
				}
			case "current-password", "new-password":
				if !strings.Contains(tag, `type="password"`) {
					t.Errorf("%s: autocomplete=%s on a non-password field: %s", name, token, tag)
				} else if !isAllowedCredentialField(tag, token) {
					t.Errorf("%s: autocomplete=%s on %s: only allowlisted credential fields may carry a password hint token; secrets must use autocomplete=off with password-manager opt-outs", name, token, tag)
				}
			case "username":
				if !strings.Contains(tag, `"username"`) {
					t.Errorf("%s: autocomplete=username on a field that is not a username: %s", name, tag)
				}
			case "email":
				if !strings.Contains(tag, "email") {
					t.Errorf("%s: autocomplete=email on a field that is not an email address: %s", name, tag)
				}
			default:
				t.Errorf("%s: unexpected autocomplete token %q: %s", name, token, tag)
			}
		}
	}
}

// API token dialogs must not carry a password field: browsers would treat the
// preceding Name input as a username and offer saved credentials.
func TestAPITokenFormsHaveNoPasswordField(t *testing.T) {
	t.Parallel()
	body, err := fs.ReadFile(files, "assets/app.js")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "token_password") {
		t.Error("app.js: API token forms must not include a password field")
	}
}

func TestPlatformAccountSearchDoesNotLookLikeLogin(t *testing.T) {
	t.Parallel()
	body, err := fs.ReadFile(files, "assets/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, tag := range inputTagPattern.FindAllString(string(body), -1) {
		if !strings.Contains(tag, `id="platform-account-search"`) {
			continue
		}
		for _, banned := range []string{"user", "email", "login"} {
			if strings.Contains(strings.ToLower(tag), banned) {
				t.Errorf("platform account search mentions %q and may trigger autofill: %s", banned, tag)
			}
		}
		return
	}
	t.Fatal("platform-account-search input not found")
}
