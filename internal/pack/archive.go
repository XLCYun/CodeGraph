package pack

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"io"
)

func readLimited(r io.Reader, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil || int64(len(b)) > limit {
		return nil, ErrIntegrity
	}
	return b, nil
}

// Accept exactly one regular executable. No archive-provided name is ever
// passed to the filesystem.
func extract(data []byte, entry string, asZip bool) ([]byte, error) {
	if asZip {
		z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil || len(z.File) != 1 {
			return nil, ErrIntegrity
		}
		item := z.File[0]
		if item.Name != entry || !item.Mode().IsRegular() {
			return nil, ErrIntegrity
		}
		r, err := item.Open()
		if err != nil {
			return nil, err
		}
		defer r.Close()
		return readLimited(r, maxExecutable)
	}
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	t := tar.NewReader(io.LimitReader(gz, maxExecutable+(1<<20)))
	h, err := t.Next()
	if err != nil || h.Typeflag != tar.TypeReg || h.Name != entry || h.Size > maxExecutable {
		return nil, ErrIntegrity
	}
	b, err := readLimited(t, maxExecutable)
	if err != nil {
		return nil, err
	}
	if _, err = t.Next(); err != io.EOF {
		return nil, ErrIntegrity
	}
	return b, nil
}
