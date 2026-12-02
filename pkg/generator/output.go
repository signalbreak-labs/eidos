package generator

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

// backupDirName is the directory inside the output root that holds the files a
// run is replacing or deleting until every write has succeeded. It exists only
// while a run is in progress; finding one at startup means an earlier run was
// killed before it could finish or roll back, and it then holds the only copy
// of the original files.
const backupDirName = ".eidos-backup"

// maxListedPaths bounds how many paths one error or diagnostic names.
const maxListedPaths = 20

// outputWrite is one file the generator is about to write. Path is relative to
// the output root and uses forward slashes on every platform.
type outputWrite struct {
	path string
	data []byte
	// replace allows an existing regular file at path to be replaced. When
	// false, an existing file is a conflict that fails the whole run before
	// anything is written.
	replace bool
}

// commitOutput writes every file in writes and deletes every path in removals
// under dir, or leaves dir as it found it.
//
// All conflicts are checked before the first change, so a refused run writes
// nothing. A failure after that point (disk full, permissions) is rolled back:
// new files are removed and replaced or deleted ones are moved back from
// backupDirName. All access goes through os.Root and additionally refuses
// symlinks, so no path can reach outside dir.
func commitOutput(dir string, writes []outputWrite, removals []string) (err error) {
	if err := os.MkdirAll(filepath.Dir(filepath.Clean(dir)), 0o750); err != nil {
		return fmt.Errorf("create output directory: %w", err)
	}
	createdRoot := false
	if err := os.Mkdir(dir, 0o750); err == nil {
		createdRoot = true
	} else if !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("create output directory: %w", err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("open output directory: %w", err)
	}
	tx := &outputTx{root: root}
	defer func() {
		if err != nil {
			err = errors.Join(err, tx.rollback())
		}
		if closeErr := root.Close(); closeErr != nil && err == nil {
			err = fmt.Errorf("close output directory: %w", closeErr)
		}
		if err != nil && createdRoot {
			_ = os.Remove(dir) //nolint:errcheck // best-effort: only an empty directory this call created can be removed
		}
	}()

	if err := preflightWrites(root, writes); err != nil {
		return err
	}
	for _, w := range writes {
		if err := tx.write(w); err != nil {
			return fmt.Errorf("write %q: %w", w.path, err)
		}
	}
	for _, p := range removals {
		if err := tx.moveAside(p); err != nil {
			return fmt.Errorf("remove stale generated file %q: %w", p, err)
		}
	}
	if err := tx.commit(); err != nil {
		return err
	}
	pruneEmptyDirs(root, removals)
	return nil
}

// preflightWrites verifies that every write can go ahead and reports all the
// files that would be overwritten without permission, so a caller sees the
// complete conflict list instead of one path per attempt.
func preflightWrites(root *os.Root, writes []outputWrite) error {
	if _, err := root.Lstat(backupDirName); err == nil {
		return fmt.Errorf("found %s in the output directory, left by an interrupted run (or a run still in progress); it holds the original copies of the files that run was replacing: move back the ones you need, delete the directory, and run again", backupDirName)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	var conflicts []string
	for _, w := range writes {
		info, err := lstatNoSymlinks(root, w.path)
		switch {
		case err != nil:
			return fmt.Errorf("write %q: %w", w.path, err)
		case info == nil:
		case info.IsDir():
			return fmt.Errorf("write %q: a directory already exists at that path", w.path)
		case !w.replace:
			conflicts = append(conflicts, w.path)
		case !info.Mode().IsRegular():
			return fmt.Errorf("write %q: refusing to replace a non-regular file", w.path)
		}
	}
	if len(conflicts) > 0 {
		noun := "file"
		if len(conflicts) > 1 {
			noun = "files"
		}
		return fmt.Errorf("refusing to overwrite existing %s %s (use --force to override); nothing was written", noun, quotedPathList(conflicts))
	}
	return nil
}

// lstatNoSymlinks returns the file info of the slash-separated path p under
// root, or nil when nothing exists there. It fails when any component of p,
// including the last one, is a symlink: following one could read, overwrite or
// delete a file the output directory does not own.
func lstatNoSymlinks(root *os.Root, p string) (fs.FileInfo, error) {
	parts := strings.Split(p, "/")
	for i := range parts {
		current := strings.Join(parts[:i+1], "/")
		info, err := root.Lstat(filepath.FromSlash(current))
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return nil, fmt.Errorf("%q is a symbolic link, which eidos does not follow inside the output directory", current)
		}
		if i == len(parts)-1 {
			return info, nil
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("%q is not a directory", current)
		}
	}
	return nil, nil
}

// outputTx records the changes made to an output directory so they can be
// undone.
type outputTx struct {
	root *os.Root
	// createdFiles and createdDirs are removed, newest first, on rollback.
	createdFiles []string
	createdDirs  []string
	// moved lists the files moved into the backup directory.
	moved      []movedFile
	haveBackup bool
}

type movedFile struct {
	original string
	backup   string
}

// write creates w.path with w.data. An existing file (only possible when
// w.replace is set; the preflight rejected every other case) is moved aside
// first, so the file is always created exclusively and a file that appeared
// after the preflight check is never overwritten.
func (tx *outputTx) write(w outputWrite) error {
	name := filepath.FromSlash(w.path)
	var perm fs.FileMode
	if w.replace {
		info, err := lstatNoSymlinks(tx.root, w.path)
		if err != nil {
			return err
		}
		if info != nil {
			if current, err := tx.root.ReadFile(name); err == nil && bytes.Equal(current, w.data) {
				return nil
			}
			perm = info.Mode().Perm()
			if err := tx.moveAside(w.path); err != nil {
				return err
			}
		}
	}
	if err := tx.mkdirAll(path.Dir(w.path)); err != nil {
		return err
	}
	out, err := tx.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o640)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return errors.New("refusing to overwrite a file that appeared while generating")
		}
		return err
	}
	tx.createdFiles = append(tx.createdFiles, w.path)
	_, writeErr := out.Write(w.data)
	if perm != 0 {
		_ = out.Chmod(perm) //nolint:errcheck // best-effort: keeping the replaced file's mode is cosmetic, and some filesystems have no modes
	}
	return errors.Join(writeErr, out.Close())
}

// mkdirAll creates dir and its missing parents, recording the ones it created.
func (tx *outputTx) mkdirAll(dir string) error {
	if dir == "." {
		return nil
	}
	parts := strings.Split(dir, "/")
	for i := range parts {
		current := strings.Join(parts[:i+1], "/")
		err := tx.root.Mkdir(filepath.FromSlash(current), 0o750)
		if err == nil {
			tx.createdDirs = append(tx.createdDirs, current)
			continue
		}
		if !errors.Is(err, fs.ErrExist) {
			return err
		}
	}
	return nil
}

// moveAside moves the file at p into the backup directory. A file that no
// longer exists is not an error: there is nothing left to preserve.
func (tx *outputTx) moveAside(p string) error {
	info, err := lstatNoSymlinks(tx.root, p)
	if err != nil || info == nil {
		return err
	}
	if !tx.haveBackup {
		if err := tx.root.Mkdir(backupDirName, 0o750); err != nil {
			return err
		}
		tx.haveBackup = true
	}
	// The original relative path is kept so the files can be put back by hand
	// if the process is killed.
	backup := path.Join(backupDirName, p)
	if err := tx.root.MkdirAll(filepath.FromSlash(path.Dir(backup)), 0o750); err != nil {
		return err
	}
	if err := tx.root.Rename(filepath.FromSlash(p), filepath.FromSlash(backup)); err != nil {
		return err
	}
	tx.moved = append(tx.moved, movedFile{original: p, backup: backup})
	return nil
}

// commit makes the changes permanent by discarding the backup.
func (tx *outputTx) commit() error {
	if !tx.haveBackup {
		return nil
	}
	if err := tx.root.RemoveAll(backupDirName); err != nil {
		// Files already deleted from the backup cannot be restored, so undoing
		// the run is no longer possible; the new output is complete.
		tx.createdFiles, tx.createdDirs, tx.moved, tx.haveBackup = nil, nil, nil, false
		return fmt.Errorf("output was written, but removing %s failed (delete it before the next run): %w", backupDirName, err)
	}
	return nil
}

// rollback undoes every recorded change. It keeps going after a failure so as
// much as possible is restored, and keeps the backup directory when a file
// could not be moved back.
func (tx *outputTx) rollback() error {
	var errs []error
	for i := len(tx.createdFiles) - 1; i >= 0; i-- {
		if err := tx.root.Remove(filepath.FromSlash(tx.createdFiles[i])); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, fmt.Errorf("roll back %q: %w", tx.createdFiles[i], err))
		}
	}
	restored := true
	for i := len(tx.moved) - 1; i >= 0; i-- {
		m := tx.moved[i]
		if err := tx.root.Rename(filepath.FromSlash(m.backup), filepath.FromSlash(m.original)); err != nil {
			restored = false
			errs = append(errs, fmt.Errorf("restore %q (its original is kept at %q): %w", m.original, m.backup, err))
		}
	}
	for i := len(tx.createdDirs) - 1; i >= 0; i-- {
		_ = tx.root.Remove(filepath.FromSlash(tx.createdDirs[i])) //nolint:errcheck // best-effort: a directory something else has written to since must stay
	}
	if tx.haveBackup && restored {
		if err := tx.root.RemoveAll(backupDirName); err != nil {
			errs = append(errs, fmt.Errorf("remove %s: %w", backupDirName, err))
		}
	}
	return errors.Join(errs...)
}

// pruneEmptyDirs removes directories that became empty as a result of removing
// stale generated files, walking up from each removed path and stopping below
// the output root. A directory that still holds anything is left alone, and
// because its ancestors cannot be empty either, the walk stops at the first
// failure. That is the normal outcome when hand-written files sit next to
// generated ones, so nothing is reported.
func pruneEmptyDirs(root *os.Root, removed []string) {
	for _, p := range removed {
		for d := path.Dir(p); d != "." && d != "/"; d = path.Dir(d) {
			if err := root.Remove(filepath.FromSlash(d)); err != nil {
				break
			}
		}
	}
}

// quotedPathList formats paths for an error or diagnostic, capped at
// maxListedPaths.
func quotedPathList(paths []string) string {
	shown := paths
	if len(shown) > maxListedPaths {
		shown = shown[:maxListedPaths]
	}
	quoted := make([]string, len(shown))
	for i, p := range shown {
		quoted[i] = strconv.Quote(p)
	}
	out := strings.Join(quoted, ", ")
	if more := len(paths) - len(shown); more > 0 {
		out += fmt.Sprintf(" and %d more", more)
	}
	return out
}
