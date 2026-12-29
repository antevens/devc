package project

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestStandardJSON(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{"plain", `{"a": 1}`, `{"a": 1}`},
		{"line comment", "{\n  // a comment\n  \"a\": 1\n}", "{\n  \n  \"a\": 1\n}"},
		{"comment at end", "{\"a\": 1} // end", "{\"a\": 1} "},
		{"block comment", `{/* x */"a": 1}`, `{ "a": 1}`},
		{"block comment slash", `{/*/ x */"a": 1}`, `{ "a": 1}`},
		{"trailing commas", `{"a": [1, 2,], "b": {"c": 3,},}`, `{"a": [1, 2], "b": {"c": 3}}`},
		{"comma before comment", "{\"a\": 1, // x\n}", "{\"a\": 1 \n}"},
		{"comment markers in strings", `{"a": "// not /* a */ comment,}"}`, `{"a": "// not /* a */ comment,}"}`},
		{"escaped quote", `{"a": "x\"//y", "b": "\\"}`, `{"a": "x\"//y", "b": "\\"}`},
		{"byte order mark", "\xef\xbb\xbf{}", "{}"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := standardJSON([]byte(tt.in))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestStandardJSONErrors(t *testing.T) {
	for _, in := range []string{`{"a": "x}`, `{"a": 1 /* x }`} {
		if _, err := standardJSON([]byte(in)); err == nil {
			t.Errorf("%q: got no error", in)
		}
	}
}

func TestWithoutInitializeCommand(t *testing.T) {
	tests := []struct {
		name, in, command string
		want              map[string]any
	}{
		{"string", `{
			// Runs on the host.
			"initializeCommand": "thunder cache-up",
			"image": "ubuntu", /* trailing */
			"features": {"a": {},},
		}`, "thunder cache-up", map[string]any{"image": "ubuntu", "features": map[string]any{"a": map[string]any{}}}},
		{"array", `{"initializeCommand": ["touch", ".env"], "image": "ubuntu"}`,
			`["touch",".env"]`, map[string]any{"image": "ubuntu"}},
		{"object", `{"initializeCommand": {"a": "x", "b": ["y"]}}`,
			`{"a":"x","b":["y"]}`, map[string]any{}},
		{"missing", `{"image": "ubuntu"}`, "", nil},
		{"blank", `{"initializeCommand": "  "}`, "", nil},
		{"empty array", `{"initializeCommand": []}`, "", nil},
		{"empty object", `{"initializeCommand": {}}`, "", nil},
		{"null", `{"initializeCommand": null}`, "", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data, command, err := withoutInitializeCommand([]byte(tt.in))
			if err != nil {
				t.Fatal(err)
			}
			if command != tt.command {
				t.Errorf("command: got %q, want %q", command, tt.command)
			}
			if tt.want == nil {
				if data != nil {
					t.Errorf("got %s, want nil", data)
				}
				return
			}
			var got map[string]any
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestWithoutInitializeCommandErrors(t *testing.T) {
	for _, in := range []string{`[]`, `{"a": }`, `{"a": "x`} {
		if _, _, err := withoutInitializeCommand([]byte(in)); err == nil {
			t.Errorf("%q: got no error", in)
		}
	}
}

func TestSkipInitializeCommand(t *testing.T) {
	dir := t.TempDir()
	p := &Project{Workspace: dir}
	args, cleanup, err := p.skipInitializeCommand()
	if err != nil {
		t.Fatal(err)
	}
	cleanup()
	if args != nil {
		t.Errorf("no config: got %v, want none", args)
	}

	config := filepath.Join(dir, ".devcontainer", "devcontainer.json")
	if err := os.MkdirAll(filepath.Dir(config), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte(`{"image": "ubuntu"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if args, cleanup, err = p.skipInitializeCommand(); err != nil {
		t.Fatal(err)
	}
	cleanup()
	if args != nil {
		t.Errorf("no initializeCommand: got %v, want none", args)
	}

	if err := os.WriteFile(config, []byte(`{"image": "ubuntu", "initializeCommand": "true"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if args, cleanup, err = p.skipInitializeCommand(); err != nil {
		t.Fatal(err)
	}
	if len(args) != 2 || args[0] != "--override-config" || filepath.Base(args[1]) != "devcontainer.json" {
		t.Fatalf("got %v, want --override-config and a devcontainer.json", args)
	}
	data, err := os.ReadFile(args[1])
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if want := map[string]any{"image": "ubuntu"}; !reflect.DeepEqual(got, want) {
		t.Errorf("override: got %v, want %v", got, want)
	}
	cleanup()
	if _, err := os.Stat(filepath.Dir(args[1])); !os.IsNotExist(err) {
		t.Errorf("override directory not removed: %v", err)
	}
}
