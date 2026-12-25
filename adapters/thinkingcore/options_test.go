package thinkingcore

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/mind-vm/thinking-core/sandbox"
)

func TestOptions(t *testing.T) {
	var got string
	pack := sandbox.Pack{Name: "files", Funcs: []sandbox.FuncSpec{{Name: "readFile", Class: sandbox.Compute,
		Handler: func(c sandbox.Call) (any, error) {
			b, _ := json.Marshal(c.Args)
			got = string(b)
			if c.String(0) == "gone" {
				return nil, errors.New("readFile: no file, call readFile(\"readFile: x\") first\nreadFile: as in the file")
			}
			return "text", nil
		}}}}
	read := Func{Name: "readFile", Options: []string{"offset", "maxLines"},
		Signature: "def read_file(path: str, offset: int | None = None, limit: int | None = None) -> str"}
	r, err := New(sandbox.New(pack), Config{Pool: newPool(t), Funcs: []Func{read}})
	if err != nil {
		t.Fatal(err)
	}
	for src, want := range map[string]string{
		`read_file("a")`:             `["a"]`,
		`read_file("a", 3)`:          `["a",{"offset":3}]`,
		`read_file("a", limit=0)`:    `["a",{"maxLines":0}]`,
		`read_file("a", 3, limit=4)`: `["a",{"maxLines":4,"offset":3}]`,
	} {
		if _, err := r.Run(context.Background(), "s.py", src, Options{}); err != nil || got != want {
			t.Errorf("%s: called with %s, want %s (%v)", src, got, want, err)
		}
	}
	// The part that may quote a file stays as it is.
	_, err = r.Run(context.Background(), "s.py", `read_file("gone")`, Options{})
	if want := "read_file: no file, call read_file(\"readFile: x\") first\nreadFile: as in the file"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("error %v, want %q", err, want)
	}

	read.Options = []string{"a", "b", "c", "d"}
	if _, err := New(sandbox.New(pack), Config{Pool: newPool(t), Funcs: []Func{read}}); err == nil {
		t.Error("more options than parameters are accepted")
	}
}
