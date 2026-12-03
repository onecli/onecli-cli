package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"testing"
)

type entry struct {
	name, body string
	typ        byte
}

func tarGz(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		hdr := &tar.Header{Name: e.name, Mode: 0o755, Size: int64(len(e.body)), Typeflag: e.typ}
		if e.typ == tar.TypeSymlink {
			hdr.Size, hdr.Linkname = 0, e.body
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if e.typ == tar.TypeReg {
			_, _ = tw.Write([]byte(e.body))
		}
	}
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

func TestExtractBinaryTakesOnlyTheTopLevelRegularFile(t *testing.T) {
	t.Parallel()
	archive := tarGz(t,
		entry{"../onecli", "escape", tar.TypeReg},
		entry{"sub/onecli", "nested", tar.TypeReg},
		entry{"README.md", "readme", tar.TypeReg},
		entry{"onecli", "the binary", tar.TypeReg},
	)
	var out bytes.Buffer
	if err := extractBinary(&out, archive, "linux"); err != nil {
		t.Fatal(err)
	}
	if out.String() != "the binary" {
		t.Fatalf("extracted %q", out.String())
	}
}

func TestExtractBinaryRefusesAnArchiveWithoutIt(t *testing.T) {
	t.Parallel()
	for name, archive := range map[string][]byte{
		"none":          tarGz(t, entry{"README.md", "readme", tar.TypeReg}),
		"only nested":   tarGz(t, entry{"bin/onecli", "x", tar.TypeReg}),
		"only symlink":  tarGz(t, entry{"onecli", "/bin/sh", tar.TypeSymlink}),
		"a directory":   tarGz(t, entry{"onecli", "", tar.TypeDir}),
		"windows name":  tarGz(t, entry{"onecli.exe", "x", tar.TypeReg}),
		"not a tar.gz":  []byte("not an archive"),
		"truncated gz":  tarGz(t, entry{"onecli", "x", tar.TypeReg})[:20],
		"empty archive": tarGz(t),
	} {
		t.Run(name, func(t *testing.T) {
			if err := extractBinary(io.Discard, archive, "linux"); err == nil {
				t.Fatal("extracted")
			}
		})
	}
}

func TestExtractBinaryFromAWindowsZip(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range map[string]string{"README.md": "readme", "onecli.exe": "the binary", "x/onecli.exe": "nested"} {
		w, _ := zw.Create(name)
		_, _ = w.Write([]byte(body))
	}
	_ = zw.Close()
	var out bytes.Buffer
	if err := extractBinary(&out, buf.Bytes(), "windows"); err != nil || out.String() != "the binary" {
		t.Fatalf("extracted %q, %v", out.String(), err)
	}
	if err := extractBinary(io.Discard, buf.Bytes(), "linux"); err == nil {
		t.Fatal("a zip read as a tar.gz")
	}
}

// A small archive that unpacks to more than any binary is refused before
// it fills the disk.
func TestExtractBinaryStopsAtTheSizeLimit(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	gz, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	tw := tar.NewWriter(gz)
	_ = tw.WriteHeader(&tar.Header{Name: "onecli", Mode: 0o755, Size: maxBinaryBytes + 1, Typeflag: tar.TypeReg})
	_, _ = io.Copy(tw, io.LimitReader(zeros{}, maxBinaryBytes+1))
	_ = tw.Close()
	_ = gz.Close()
	if err := extractBinary(io.Discard, buf.Bytes(), "linux"); !errors.Is(err, errTooLarge) {
		t.Fatalf("err = %v, want errTooLarge", err)
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func TestAssetName(t *testing.T) {
	t.Parallel()
	v := Version{3, 6, 0}
	if got := assetName(v, "linux", "arm64"); got != "onecli_3.6.0_linux_arm64.tar.gz" {
		t.Error(got)
	}
	if got := assetName(v, "windows", "amd64"); got != "onecli_3.6.0_windows_amd64.zip" {
		t.Error(got)
	}
}
