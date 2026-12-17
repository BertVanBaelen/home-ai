package gateway

// These tests keep the add-on files (home-ai/config.yaml, the translations and
// DOCS.md) and the Go code in step: Home Assistant writes the options file from
// the schema, LoadConfig reads it, and a name that differs on one side means an
// option that silently does nothing. The standard library has no YAML parser, so
// addonYAML reads the one shape these files use.

import (
	"fmt"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const addonDir = "../../home-ai/"

// addonYAML flattens a file of nested maps, lists of maps and one-line scalars
// into path -> value. A list item adds the path part "[]" and a quoted value
// loses its quotes: schema.clients.[].name is "str(1,40)". A key with nothing
// after the colon has no entry of its own, only its children.
// shortcut: no multi-line scalars, anchors, flow maps, trailing comments or a
// list at the same indent as its key; the files keep this shape. A real YAML
// parser (python's yaml.safe_load) is the check that they are valid YAML.
func addonYAML(t *testing.T, file string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(addonDir + file)
	if err != nil {
		t.Fatal(err)
	}
	type frame struct {
		indent int
		key    string
	}
	var stack []frame
	pop := func(indent int) {
		for len(stack) > 0 && stack[len(stack)-1].indent >= indent {
			stack = stack[:len(stack)-1]
		}
	}
	out := map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimRight(line, "\r")
		text := strings.TrimLeft(line, " ")
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		indent := len(line) - len(text)
		if rest, ok := strings.CutPrefix(text, "- "); ok {
			pop(indent)
			stack = append(stack, frame{indent, "[]"})
			indent += 2
			text = strings.TrimLeft(rest, " ")
		}
		key, val, hasVal := strings.Cut(text, ": ")
		if !hasVal {
			key = strings.TrimSuffix(text, ":")
		}
		pop(indent)
		path := key
		for i := len(stack) - 1; i >= 0; i-- {
			path = stack[i].key + "." + path
		}
		if !hasVal {
			stack = append(stack, frame{indent, key})
			continue
		}
		val = strings.TrimSpace(val)
		if len(val) >= 2 && val[0] == '"' && val[len(val)-1] == '"' {
			val = val[1 : len(val)-1]
		}
		out[path] = val
	}
	return out
}

// addonKeys lists the distinct first path parts under prefix, sorted.
func addonKeys(m map[string]string, prefix string) []string {
	seen := map[string]bool{}
	for p := range m {
		if rest, ok := strings.CutPrefix(p, prefix); ok {
			seen[strings.SplitN(rest, ".", 2)[0]] = true
		}
	}
	keys := make([]string, 0, len(seen))
	for k := range seen {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// jsonNames lists the option names a struct reads from the options file, sorted.
func jsonNames(v any) []string {
	rt := reflect.TypeOf(v)
	var names []string
	for i := 0; i < rt.NumField(); i++ {
		names = append(names, strings.Split(rt.Field(i).Tag.Get("json"), ",")[0])
	}
	slices.Sort(names)
	return names
}

// addonSpec splits a schema entry such as "str(,500)?" into its kind, the
// bounds inside the brackets (lo and hi, either may be empty) and the ? flag.
func addonSpec(s string) (kind, arg string, optional bool) {
	s, optional = strings.CutSuffix(s, "?")
	kind, arg, _ = strings.Cut(s, "(")
	return kind, strings.TrimSuffix(arg, ")"), optional
}

func TestAddonOptionsMatchTheCode(t *testing.T) {
	cfg := addonYAML(t, "config.yaml")

	t.Run("option names", func(t *testing.T) {
		if got, want := addonKeys(cfg, "schema."), jsonNames(Config{}); !slices.Equal(got, want) {
			t.Errorf("schema options %v, Config reads %v", got, want)
		}
		if got, want := addonKeys(cfg, "schema.clients.[]."), jsonNames(Client{}); !slices.Equal(got, want) {
			t.Errorf("client fields in the schema %v, Client reads %v", got, want)
		}
		for _, o := range addonKeys(cfg, "options.") {
			if !slices.Contains(addonKeys(cfg, "schema."), o) {
				t.Errorf("options has %q, which is not in the schema", o)
			}
		}
		// A list of objects cannot be optional, so its default is the empty list: no client, nobody can call.
		if cfg["options.clients"] != "[]" {
			t.Errorf("options.clients = %q, want []", cfg["options.clients"])
		}
	})

	t.Run("required and optional", func(t *testing.T) {
		// A top-level option without ? would block the install before a provider is chosen, and an item
		// field added later without ? would block every update; api_key is a password so it is never shown.
		for _, o := range []string{"provider", "api_key", "model", "base_url"} {
			if _, _, opt := addonSpec(cfg["schema."+o]); !opt {
				t.Errorf("%s must be optional", o)
			}
		}
		if kind, _, _ := addonSpec(cfg["schema.api_key"]); kind != "password" {
			t.Errorf("api_key is %q, want password", kind)
		}
		for _, f := range addonKeys(cfg, "schema.clients.[].") {
			_, _, opt := addonSpec(cfg["schema.clients.[]."+f])
			if wantReq := f == "name" || f == "secret" || f == "profile"; opt == wantReq {
				t.Errorf("client field %s: optional=%t, want %t", f, opt, !wantReq)
			}
		}
	})

	// A client that passes validateClients; each case below changes one field.
	valid := func() Client {
		return Client{Name: "saldo", Secret: strings.Repeat("s", minSecretLength), Profile: "saldo-categorise", DailyLimit: defaultDailyLimit}
	}
	accepts := func(c Client) bool { return validateClients([]Client{c}) == nil }
	spec := func(field string) (kind string, lo, hi string) {
		kind, arg, _ := addonSpec(cfg["schema.clients.[]."+field])
		lo, hi, _ = strings.Cut(arg, ",")
		return kind, lo, hi
	}

	t.Run("name length", func(t *testing.T) {
		kind, lo, hi := spec("name")
		minN, _ := strconv.Atoi(lo)
		maxN, _ := strconv.Atoi(hi)
		c := valid()
		if kind != "str" || minN != 1 || maxN < 1 {
			t.Fatalf("name is %s(%s,%s)", kind, lo, hi)
		}
		for n, want := range map[int]bool{minN - 1: false, minN: true, maxN: true, maxN + 1: false} {
			c.Name = strings.Repeat("a", n)
			if accepts(c) != want {
				t.Errorf("a name of %d characters: accepted=%t, want %t", n, !want, want)
			}
		}
	})
	t.Run("secret length", func(t *testing.T) {
		kind, lo, hi := spec("secret")
		if min, _ := strconv.Atoi(lo); kind != "password" || min != minSecretLength || hi != "" {
			t.Errorf("secret is %s(%s,%s), the code wants password(%d,)", kind, lo, hi, minSecretLength)
		}
	})
	t.Run("profiles", func(t *testing.T) {
		kind, list, _ := spec("profile")
		var want []string
		for name := range profiles {
			want = append(want, name)
		}
		slices.Sort(want)
		if got := strings.Split(list, "|"); kind != "list" || !slices.Equal(got, want) {
			t.Errorf("profile %s(%v), the gateway has %v", kind, got, want)
		}
	})
	t.Run("daily limit", func(t *testing.T) {
		kind, lo, hi := spec("daily_limit")
		minN, _ := strconv.Atoi(lo)
		maxN, _ := strconv.Atoi(hi)
		c := valid()
		if kind != "int" || minN != 1 || maxN != maxDailyLimit {
			t.Fatalf("daily_limit is %s(%s,%s), the code wants int(1,%d)", kind, lo, hi, maxDailyLimit)
		}
		for n, want := range map[int]bool{minN - 1: false, minN: true, maxN: true, maxN + 1: false} {
			c.DailyLimit = n
			if accepts(c) != want {
				t.Errorf("daily_limit %d: accepted=%t, want %t", n, !want, want)
			}
		}
	})
	t.Run("context length", func(t *testing.T) {
		kind, lo, hi := spec("context")
		maxN, _ := strconv.Atoi(hi)
		c := valid()
		if kind != "str" || lo != "" || maxN != maxContextRunes {
			t.Fatalf("context is %s(%s,%s), the code wants str(,%d)", kind, lo, hi, maxContextRunes)
		}
		for n, want := range map[int]bool{maxN: true, maxN + 1: false} {
			c.Context = strings.Repeat("é", n) // runes, not bytes
			if accepts(c) != want {
				t.Errorf("context of %d characters: accepted=%t, want %t", n, !want, want)
			}
		}
	})
	t.Run("providers", func(t *testing.T) {
		kind, list, _ := addonSpec(cfg["schema.provider"])
		if kind != "list" {
			t.Fatalf("provider is %q", kind)
		}
		for _, name := range strings.Split(list, "|") {
			if _, err := Preset(name, "key", "model", "https://example.test/v1"); err != nil {
				t.Errorf("provider %s in the schema: %v", name, err)
			}
		}
	})

	t.Run("identity", func(t *testing.T) {
		// Slug, image and ports are fixed by the plan: another add-on id would be a new add-on.
		for path, want := range map[string]string{
			"slug": "home-ai", "image": "ghcr.io/bertvanbaelen/home-ai", "ingress_port": "8100", "ports.8099/tcp": "null",
		} {
			if cfg[path] != want {
				t.Errorf("%s = %q, want %q", path, cfg[path], want)
			}
		}
	})
}

func TestAddonTranslationsCoverEveryOption(t *testing.T) {
	cfg := addonYAML(t, "config.yaml")
	options, fields := addonKeys(cfg, "schema."), addonKeys(cfg, "schema.clients.[].")
	for _, lang := range []string{"en", "nl"} {
		t.Run(lang, func(t *testing.T) {
			tr := addonYAML(t, "translations/"+lang+".yaml")
			if got := addonKeys(tr, "configuration."); !slices.Equal(got, options) {
				t.Errorf("translated options %v, schema has %v", got, options)
			}
			if got := addonKeys(tr, "configuration.clients.fields."); !slices.Equal(got, fields) {
				t.Errorf("translated client fields %v, schema has %v", got, fields)
			}
			var paths []string
			for _, o := range options {
				paths = append(paths, "configuration."+o)
			}
			for _, f := range fields {
				paths = append(paths, "configuration.clients.fields."+f)
			}
			for _, p := range paths { // a name is required at every level; the description is ours to insist on
				for _, leaf := range []string{".name", ".description"} {
					if strings.TrimSpace(tr[p+leaf]) == "" {
						t.Errorf("%s is missing or empty", p+leaf)
					}
				}
			}
			// Nothing but those keys: a stray level (an index, "items") would not be read by Home Assistant.
			for p := range tr {
				if !strings.HasPrefix(p, "configuration.") {
					t.Errorf("unexpected top-level key in %s.yaml: %s", lang, p)
				}
			}
		})
	}
}

func TestDocsNameEveryOptionAndProfileField(t *testing.T) {
	raw, err := os.ReadFile(addonDir + "DOCS.md")
	if err != nil {
		t.Fatal(err)
	}
	docs := string(raw)
	cfg := addonYAML(t, "config.yaml")
	names := append(addonKeys(cfg, "schema."), addonKeys(cfg, "schema.clients.[].")...)
	for _, p := range profiles {
		names = append(names, p.Name)
		for _, f := range p.Fields {
			names = append(names, f.Name)
		}
	}
	for _, n := range names {
		if !strings.Contains(docs, fmt.Sprintf("`%s`", n)) {
			t.Errorf("DOCS.md never mentions `%s`", n)
		}
	}
}

// A secret copied unedited from a sample in DOCS.md must never be a working secret:
// whatever the documentation shows as a secret has to be refused by the gateway's own
// check (and by Home Assistant's password(16,)), or a pasted sample becomes a public secret.
func TestDocsSampleSecretIsRefused(t *testing.T) {
	raw, err := os.ReadFile(addonDir + "DOCS.md")
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, line := range strings.Split(string(raw), "\n") {
		val, ok := strings.CutPrefix(strings.TrimSpace(line), "secret: ")
		if !ok {
			continue
		}
		found++
		val, _, _ = strings.Cut(val, " #") // a YAML comment
		val = strings.Trim(strings.TrimSpace(val), `"'`)
		c := Client{Name: "saldo", Secret: val, Profile: "saldo-categorise", DailyLimit: defaultDailyLimit}
		if validateClients([]Client{c}) == nil {
			t.Errorf("the sample secret %q of DOCS.md passes validation: an unedited paste would be a working, public secret", val)
		}
	}
	if found == 0 {
		t.Error("DOCS.md has no sample secret (a line starting with `secret: `): the test has nothing to check")
	}
}
