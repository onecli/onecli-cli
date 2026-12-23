package cli

import "testing"

func TestBatchCmdLine(t *testing.T) {
	for in, want := range map[string]string{
		`a b`:      `"a b"`,
		`a&calc`:   `"a&calc"`,
		`say "hi"`: `"say ""hi"""`,
		`"&calc&"`: `"""&calc&"""`,
		`C:\x\`:    `"C:\x\\"`,
		`%PATH%`:   `"%%cd:~,%PATH%%cd:~,%"`,
		``:         `""`,
	} {
		got, err := batchCmdLine(`C:\n\claude.cmd`, []string{in})
		if full := `cmd.exe /e:ON /v:OFF /d /c ""C:\n\claude.cmd" ` + want + `"`; err != nil || got != full {
			t.Errorf("%q: got %s (%v), want %s", in, got, err, full)
		}
	}
	for _, bad := range []string{"a\nb", "a\rb", "a\x00b"} {
		if _, err := batchCmdLine(`c.cmd`, []string{bad}); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
	for _, bad := range []string{`C:\%TEMP%\x.cmd`, `C:\a".cmd`} {
		if _, err := batchCmdLine(bad, nil); err == nil {
			t.Errorf("script path %q was accepted", bad)
		}
	}
}
