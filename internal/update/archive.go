package update

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
)

// assetName is the archive a release publishes for one platform, as
// .goreleaser.yaml names it: onecli_3.6.0_linux_amd64.tar.gz, or .zip on
// Windows.
func assetName(v Version, goos, goarch string) string {
	ext := ".tar.gz"
	if goos == "windows" {
		ext = ".zip"
	}
	return "onecli_" + v.String() + "_" + goos + "_" + goarch + ext
}

// binaryName is the CLI's file name in the archive.
func binaryName(goos string) string {
	if goos == "windows" {
		return "onecli.exe"
	}
	return "onecli"
}

// errTooLarge is an archive entry larger than maxBinaryBytes.
var errTooLarge = errors.New("the binary in the archive is too large")

// extractBinary copies the CLI from goos's archive to w: the regular file
// at the archive's top named as binaryName says. Only that entry is read
// and nothing is written anywhere else, so no path in the archive is ever
// used.
func extractBinary(w io.Writer, archive []byte, goos string) error {
	name := binaryName(goos)
	r, err := openEntry(archive, name, goos == "windows")
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	n, err := io.Copy(w, io.LimitReader(r, maxBinaryBytes+1))
	if err != nil {
		return fmt.Errorf("reading %s from the archive: %w", name, err)
	}
	if n > maxBinaryBytes {
		return errTooLarge
	}
	return nil
}

// openEntry opens the regular file called name in a tar.gz or zip archive.
func openEntry(archive []byte, name string, zipped bool) (io.ReadCloser, error) {
	if zipped {
		zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
		if err != nil {
			return nil, fmt.Errorf("reading the archive: %w", err)
		}
		for _, f := range zr.File {
			if f.Name == name && f.Mode().IsRegular() {
				return f.Open()
			}
		}
		return nil, fmt.Errorf("%w: the archive has no %s", ErrVerify, name)
	}
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, fmt.Errorf("reading the archive: %w", err)
	}
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("%w: the archive has no %s", ErrVerify, name)
		}
		if err != nil {
			return nil, fmt.Errorf("reading the archive: %w", err)
		}
		if hdr.Name == name && hdr.Typeflag == tar.TypeReg {
			return io.NopCloser(tr), nil
		}
	}
}
