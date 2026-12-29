// Package archive builds tar archives, in memory or as a stream, to copy
// files into containers.
package archive

import (
	"archive/tar"
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// Archive is a tar archive built in memory, or written to a stream. Errors
// are kept and returned by Bytes or Close.
type Archive struct {
	buf      bytes.Buffer
	tw       *tar.Writer
	uid, gid int
	err      error
}

// New returns an archive built in memory whose entries are owned by uid and
// gid. The owners only apply when the archive is extracted as root.
func New(uid, gid int) *Archive {
	a := &Archive{uid: uid, gid: gid}
	a.tw = tar.NewWriter(&a.buf)
	return a
}

// NewStream returns an archive that writes its entries to w as they are
// added, owned by uid and gid. Close finishes it.
func NewStream(w io.Writer, uid, gid int) *Archive {
	a := &Archive{uid: uid, gid: gid}
	a.tw = tar.NewWriter(w)
	return a
}

// Entry returns the entry name of an absolute path, for archives extracted
// at the root directory.
func Entry(absPath string) string {
	return strings.TrimPrefix(absPath, "/")
}

// AddDir adds a directory entry.
func (a *Archive) AddDir(name string, mode fs.FileMode) {
	a.write(&tar.Header{Typeflag: tar.TypeDir, Name: name + "/", Mode: int64(mode.Perm()), ModTime: time.Now()}, nil)
}

// AddFile adds a file with the given contents.
func (a *Archive) AddFile(name string, data []byte, mode fs.FileMode) {
	a.write(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: int64(mode.Perm()), Size: int64(len(data)), ModTime: time.Now()}, data)
}

// AddTree adds the file or directory src as name, following symlinks. A
// missing src is ignored, as are unreadable files, broken symlinks and
// special files. skip lists entries of src that are left out with everything
// inside them, as slash separated paths relative to src.
func (a *Archive) AddTree(name, src string, skip map[string]bool) error {
	return a.AddTreeFunc(name, src, skip, nil)
}

// AddTreeFunc is AddTree adding only the regular files for which include,
// given the file's entry name and information, returns true. A nil include
// adds every file.
func (a *Archive) AddTreeFunc(name, src string, skip map[string]bool, include func(name string, info fs.FileInfo) bool) error {
	return a.addPath(name, src, ".", skip, include, map[string]bool{})
}

// Bytes finishes the archive and returns its contents.
func (a *Archive) Bytes() ([]byte, error) {
	if a.err != nil {
		return nil, fmt.Errorf("build archive: %w", a.err)
	}
	if err := a.tw.Close(); err != nil {
		return nil, fmt.Errorf("build archive: %w", err)
	}
	return a.buf.Bytes(), nil
}

// Close finishes an archive from NewStream.
func (a *Archive) Close() error {
	if a.err != nil {
		return fmt.Errorf("build archive: %w", a.err)
	}
	if err := a.tw.Close(); err != nil {
		return fmt.Errorf("build archive: %w", err)
	}
	return nil
}

func (a *Archive) write(h *tar.Header, data []byte) {
	if a.err != nil {
		return
	}
	h.Uid, h.Gid = a.uid, a.gid
	if a.err = a.tw.WriteHeader(h); a.err == nil && data != nil {
		_, a.err = a.tw.Write(data)
	}
}

// writeFrom writes an entry with h.Size bytes of contents read from r.
func (a *Archive) writeFrom(h *tar.Header, r io.Reader) {
	if a.err != nil {
		return
	}
	h.Uid, h.Gid = a.uid, a.gid
	if a.err = a.tw.WriteHeader(h); a.err == nil {
		_, a.err = io.CopyN(a.tw, r, h.Size)
	}
}

// addPath adds src as name and the regular files include accepts, leaving
// out the entries in skip. rel is src's path relative to the source of the
// tree, "." for the source itself. ancestors holds the real paths of the
// directories being added, to stop at symlink loops.
func (a *Archive) addPath(name, src, rel string, skip map[string]bool, include func(string, fs.FileInfo) bool, ancestors map[string]bool) error {
	info, err := os.Stat(src)
	if os.IsNotExist(err) || os.IsPermission(err) {
		return nil
	}
	if err != nil {
		return err
	}

	switch {
	case info.Mode().IsRegular():
		if include != nil && !include(name, info) {
			return nil
		}
		f, err := os.Open(src)
		if os.IsPermission(err) {
			return nil
		}
		if err != nil {
			return err
		}
		defer f.Close()
		a.writeFrom(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: int64(info.Mode().Perm()), Size: info.Size(), ModTime: info.ModTime()}, f)
	case info.IsDir():
		real, err := filepath.EvalSymlinks(src)
		if err != nil {
			return err
		}
		if ancestors[real] {
			return nil
		}
		ancestors[real] = true
		defer delete(ancestors, real)

		entries, err := os.ReadDir(src)
		if os.IsPermission(err) {
			return nil
		}
		if err != nil {
			return err
		}
		a.write(&tar.Header{Typeflag: tar.TypeDir, Name: name + "/", Mode: int64(info.Mode().Perm()), ModTime: info.ModTime()}, nil)
		for _, e := range entries {
			entryRel := path.Join(rel, e.Name())
			if skip[entryRel] {
				continue
			}
			if err := a.addPath(path.Join(name, e.Name()), filepath.Join(src, e.Name()), entryRel, skip, include, ancestors); err != nil {
				return err
			}
		}
	}
	return a.err
}
