package share

import (
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

// debounce is the time without changes before a tree is reported.
const debounce = 300 * time.Millisecond

// Watcher calls a function for each shared tree that changes on the host.
type Watcher struct {
	fs       *fsnotify.Watcher
	log      *slog.Logger
	onChange func(Tree)
	// dirs maps each watched directory to its place in a tree.
	dirs map[string]treeDir

	mu      sync.Mutex
	pending map[string]*time.Timer
	running sync.Mutex
	done    chan struct{}
}

// treeDir is a place in a tree.
type treeDir struct {
	tree Tree
	// name is the path relative to the tree, slash separated, "." for the
	// tree itself.
	name string
}

// child returns the place of rel, a slash separated path relative to d.
func (d treeDir) child(rel string) treeDir {
	return treeDir{tree: d.tree, name: path.Join(d.name, rel)}
}

// skipped reports whether the tree does not share the entry at d.
func (d treeDir) skipped() bool {
	return d.tree.Skip[d.name]
}

// Watch starts calling onChange for each of Trees that changes, once no
// further change has been seen for debounce. Calls are serialised. Errors
// are logged.
func Watch(home string, log *slog.Logger, onChange func(Tree)) (*Watcher, error) {
	fsw, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	w := &Watcher{
		fs:       fsw,
		log:      log,
		onChange: onChange,
		dirs:     map[string]treeDir{},
		pending:  map[string]*time.Timer{},
		done:     make(chan struct{}),
	}
	for _, t := range Trees {
		root, err := filepath.EvalSymlinks(filepath.Join(home, t.Name))
		if err != nil {
			continue
		}
		w.add(root, treeDir{tree: t, name: "."})
	}
	go w.loop()
	return w, nil
}

// Close stops watching and waits for a running call of onChange to return.
func (w *Watcher) Close() error {
	err := w.fs.Close()
	<-w.done
	w.mu.Lock()
	for _, timer := range w.pending {
		timer.Stop()
	}
	w.mu.Unlock()
	w.running.Lock()
	return err
}

// add watches dir, at its place in a tree, its subdirectories and the
// targets of symlinks in them, leaving out the entries the tree skips.
func (w *Watcher) add(dir string, at treeDir) {
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			w.log.Warn("watch", "path", p, "err", err)
			return nil
		}
		place := at.child(filepath.ToSlash(rel))
		if place.skipped() {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			w.addTarget(p, place)
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		if _, ok := w.dirs[p]; ok {
			return filepath.SkipDir
		}
		if err := w.fs.Add(p); err != nil {
			w.log.Warn("watch", "path", p, "err", err)
			return filepath.SkipDir
		}
		w.dirs[p] = place
		return nil
	})
}

// addTarget watches the target of the symlink at p, at its place in a tree:
// a directory tree, or the directory holding a file, which stands in for the
// directory of the symlink.
func (w *Watcher) addTarget(p string, at treeDir) {
	target, err := filepath.EvalSymlinks(p)
	if err != nil {
		return
	}
	info, err := os.Stat(target)
	if err != nil {
		return
	}
	if info.IsDir() {
		w.add(target, at)
		return
	}
	dir := filepath.Dir(target)
	if _, ok := w.dirs[dir]; ok {
		return
	}
	if err := w.fs.Add(dir); err != nil {
		w.log.Warn("watch", "path", dir, "err", err)
		return
	}
	w.dirs[dir] = treeDir{tree: at.tree, name: path.Dir(at.name)}
}

func (w *Watcher) loop() {
	defer close(w.done)
	for {
		select {
		case event, ok := <-w.fs.Events:
			if !ok {
				return
			}
			dir, ok := w.dirs[filepath.Dir(event.Name)]
			if !ok {
				continue
			}
			place := dir.child(filepath.Base(event.Name))
			if place.skipped() {
				continue
			}
			if event.Has(fsnotify.Create) {
				if info, err := os.Stat(event.Name); err == nil && info.IsDir() {
					w.add(event.Name, place)
				}
			}
			w.schedule(place.tree)
		case err, ok := <-w.fs.Errors:
			if !ok {
				return
			}
			w.log.Warn("watch", "err", err)
		}
	}
}

// schedule calls onChange for t once no change has been seen for the
// debounce interval.
func (w *Watcher) schedule(t Tree) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if timer, ok := w.pending[t.Name]; ok {
		timer.Reset(debounce)
		return
	}
	w.pending[t.Name] = time.AfterFunc(debounce, func() {
		w.mu.Lock()
		delete(w.pending, t.Name)
		w.mu.Unlock()

		w.running.Lock()
		defer w.running.Unlock()
		w.onChange(t)
	})
}
