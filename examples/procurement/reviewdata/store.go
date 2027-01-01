// Package reviewdata owns the offline lifecycle of the local procurement
// demo. No business tables are edited. Runtime alone initializes a new run.
package reviewdata

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
)

const (
	active = "data"
	prefix = "snapshot-"
)

// Store owns the same exclusive directory lock for a server's lifetime and
// for each maintenance operation. The parent directory never moves.
type Store struct {
	root *os.Root
	lock *os.File
}

func Open(dir string) (*Store, error) {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("采购演示目录必须是本机私有目录")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	lock, err := root.Open(".")
	if err == nil {
		err = lockExclusive(lock)
	}
	if err != nil {
		if lock != nil {
			lock.Close()
		}
		root.Close()
		return nil, fmt.Errorf("无法独占采购演示目录，请先停止已运行的样例: %w", err)
	}
	return &Store{root: root, lock: lock}, nil
}

func (s *Store) Close() error {
	return errors.Join(s.root.Close(), s.lock.Close())
}

func privateDirectory(root *os.Root, name string) error {
	info, err := root.Lstat(name)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errors.New("演示数据必须存放在私有目录，不能引用链接")
	}
	return nil
}

// Prepare is called only by the host, never by a listing or a restore.
func (s *Store) Prepare() error {
	_, err := s.files(active)
	if errors.Is(err, fs.ErrNotExist) {
		return s.root.Mkdir(active, 0700)
	}
	return err
}

// Only uploads inside the locked data directory move with SQLite.
// Refuse an independently populated upload store outside that boundary.
func (s *Store) checkUploads() error {
	err := privateDirectory(s.root, "uploads")
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	items, err := fs.ReadDir(s.root.FS(), "uploads")
	if err != nil || len(items) != 0 {
		return errors.New("上传目录不可读或已有文件，不能单独切换采购数据")
	}
	return nil
}

type storedFile struct {
	fs.FileInfo
	relative string
}

func (s *Store) files(dir string) ([]storedFile, error) {
	if err := privateDirectory(s.root, dir); err != nil {
		return nil, err
	}
	root, err := s.root.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	var files []storedFile
	hasDB := false
	err = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || name == "." {
			return err
		}
		if entry.IsDir() && (name == "uploads" || path.Dir(name) == "uploads") {
			return privateDirectory(root, name)
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || !singleLink(info) {
			return errors.New("数据目录中存在链接、非普通文件或非私有文件")
		}
		if name == "runtime.db" && info.Size() > 0 {
			hasDB = true
		}
		files = append(files, storedFile{FileInfo: info, relative: name})
		return nil
	})
	if err != nil {
		return nil, err
	}
	// Trade creates its key before the first SQLite open. A startup failure
	// in between must allow a retry with the same key, never a new key.
	if len(files) > 0 && !hasDB && !(len(files) == 1 && files[0].relative == tradeKey) {
		return nil, errors.New("演示数据不完整，缺少有效的 runtime.db")
	}
	return files, nil
}

// Hash every file, including any WAL, shared-memory sidecar and first-login
// credential. Length prefixes bind unambiguous filenames and byte boundaries.
// No credentials or order contents are printed or exported.
func (s *Store) fingerprint(dir string) (string, error) {
	files, err := s.files(dir)
	if err != nil {
		return "", err
	}
	if len(files) == 0 || len(files) == 1 && files[0].relative == tradeKey {
		return "", errors.New("未找到已初始化的采购演示库")
	}
	h := sha256.New()
	for _, f := range files {
		fmt.Fprintf(h, "%d:%s:%d:", len(f.relative), f.relative, f.Size())
		src, err := s.root.Open(dir + "/" + f.relative)
		if err != nil {
			return "", err
		}
		if opened, err := src.Stat(); err != nil || !os.SameFile(f.FileInfo, opened) {
			src.Close()
			return "", errors.New("归档期间文件被替换")
		}
		n, readErr := io.Copy(h, src)
		if err := errors.Join(readErr, src.Close()); err != nil {
			return "", err
		}
		if n != f.Size() {
			return "", errors.New("归档期间文件发生变化")
		}
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

func validID(id string) bool {
	return len(id) == 2*sha256.Size && strings.Trim(id, "0123456789abcdef") == ""
}

func (s *Store) Snapshots() ([]string, error) {
	entries, err := fs.ReadDir(s.root.FS(), ".")
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, entry := range entries {
		id, ok := strings.CutPrefix(entry.Name(), prefix)
		if ok && entry.IsDir() && validID(id) {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// Each operation is a single same-directory rename. Requiring an unused slot
// avoids both overwriting a later run and a two-rename crash window.
func (s *Store) move(from, to string) error {
	if err := s.checkUploads(); err != nil {
		return err
	}
	if _, err := s.root.Lstat(to); !errors.Is(err, fs.ErrNotExist) {
		return errors.New("目标已存在或不可检查。恢复前请先归档当前演示数据")
	}
	return s.root.Rename(from, to)
}

func (s *Store) Reset() (string, error) {
	id, err := s.fingerprint(active)
	if err != nil {
		return "", err
	}
	if err := s.move(active, prefix+id); err != nil {
		return "", err
	}
	return id, nil
}

func (s *Store) Restore(id string) error {
	if !validID(id) {
		return errors.New("请指定完整的采购快照编号")
	}
	actual, err := s.fingerprint(prefix + id)
	if err != nil {
		return err
	}
	if actual != id {
		return errors.New("采购快照的内容已变化，拒绝恢复")
	}
	return s.move(prefix+id, active)
}
