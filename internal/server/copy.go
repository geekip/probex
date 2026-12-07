package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"probex/internal/files"
	"probex/internal/protocol"

	"github.com/mattn/go-isatty"
)

type copyPath struct{ node, path string }

func parseCopyPath(raw string, windows bool) (copyPath, error) {
	if raw == "" {
		return copyPath{}, fmt.Errorf("empty copy path")
	}
	colon := strings.IndexByte(raw, ':')
	slash := strings.IndexAny(raw, "/\\")
	if colon < 0 || slash >= 0 && slash < colon || windows && colon == 1 && ((raw[0] >= 'A' && raw[0] <= 'Z') || (raw[0] >= 'a' && raw[0] <= 'z')) {
		return copyPath{path: raw}, nil
	}
	node, p := raw[:colon], raw[colon+1:]
	if !validName(node) || p == "" {
		return copyPath{}, fmt.Errorf("invalid node path %q", raw)
	}
	return copyPath{node: node, path: p}, nil
}
func parseCopyPaths(args []string, windows bool) ([]copyPath, error) {
	if len(args) < 2 {
		return nil, fmt.Errorf("usage: probex-server cp [-r] [-f] [--server URL] SOURCE... DESTINATION")
	}
	result := make([]copyPath, 0, len(args))
	for _, arg := range args {
		p, err := parseCopyPath(arg, windows)
		if err != nil {
			return nil, err
		}
		result = append(result, p)
	}
	to := result[len(result)-1]
	for _, from := range result[:len(result)-1] {
		if from.node == to.node {
			return nil, fmt.Errorf("cp requires different source and destination endpoints")
		}
	}
	return result, nil
}

type copyClient struct {
	admin            *adminClient
	fileOwner        string
	ctx              context.Context
	conn             *protocol.NativeSession
	node             protocol.Node
	recursive, force bool
	input            *bufio.Reader
}

func (c *copyClient) metadata(req files.Request, result any) error {
	_, err := c.file(req, nil, func(_ files.Reply, body io.Reader) error { return json.NewDecoder(body).Decode(result) })
	return err
}

func (c *copyClient) stat(p string) (files.Entry, bool, error) {
	if c.node.ID != "" {
		var entry files.Entry
		err := c.metadata(files.Request{Op: "stat", Path: p}, &entry)
		var failure *files.Failure
		if errors.As(err, &failure) && failure.Code == "not_found" {
			return files.Entry{}, false, nil
		}
		return entry, err == nil, err
	}
	p, err := filepath.Abs(p)
	if err != nil {
		return files.Entry{}, false, err
	}
	info, err := os.Lstat(p)
	if errors.Is(err, os.ErrNotExist) {
		return files.Entry{}, false, nil
	}
	if err != nil {
		return files.Entry{}, false, err
	}
	kind := "special"
	if info.Mode()&os.ModeSymlink != 0 {
		kind = "symlink"
	} else if info.IsDir() {
		kind = "directory"
	} else if info.Mode().IsRegular() {
		kind = "file"
	}
	size := info.Size()
	return files.Entry{Name: info.Name(), Path: p, Type: kind, Size: &size}, true, nil
}
func (c *copyClient) remoteJoin(parent, name string) string {
	return remoteCopyPath(parent, name, c.node.Info.OS == "windows")
}
func remoteCopyPath(parent, name string, windows bool) string {
	if windows {
		return strings.TrimRight(parent, "/\\") + "\\" + name
	}
	return path.Join(parent, name)
}
func validCopyFilename(name string, windows bool) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\x00") &&
		(!windows || !strings.ContainsAny(name, "\\:") && strings.TrimRight(name, ". ") == name)
}
func (c *copyClient) join(parent, name string) (string, error) {
	remote := c.node.ID != ""
	windows := remote && c.node.Info.OS == "windows" || !remote && os.PathSeparator == '\\'
	if !validCopyFilename(name, windows) || !remote && !filepath.IsLocal(name) {
		return "", fmt.Errorf("invalid destination filename %q", name)
	}
	if remote {
		return c.remoteJoin(parent, name), nil
	}
	return filepath.Join(parent, name), nil
}
func (c *copyClient) confirm(destination string) error {
	if c.force {
		return nil
	}
	if !isatty.IsTerminal(os.Stdin.Fd()) {
		return fmt.Errorf("destination %s exists; use -f to overwrite in non-interactive mode", destination)
	}
	fmt.Fprintf(os.Stderr, "Overwrite %s? [y/N] ", destination)
	type answer struct {
		line string
		err  error
	}
	result := make(chan answer, 1)
	go func() { line, err := c.input.ReadString('\n'); result <- answer{line, err} }()
	select {
	case <-c.ctx.Done():
		return c.ctx.Err()
	case answer := <-result:
		if answer.err != nil {
			return answer.err
		}
		if strings.EqualFold(strings.TrimSpace(answer.line), "y") || strings.EqualFold(strings.TrimSpace(answer.line), "yes") {
			return nil
		}
		return fmt.Errorf("overwrite declined: %s", destination)
	}
}
func copyNativeCommand(ctx context.Context, admin *adminClient, paths []copyPath, recursive, force bool) error {
	base := copyClient{ctx: ctx, admin: admin, recursive: recursive, force: force, input: bufio.NewReader(os.Stdin)}
	var nodes []protocol.Node
	if err := admin.call(ctx, "nodes.list", "", "", nil, &nodes); err != nil {
		return err
	}
	clients := map[string]*copyClient{"": &base}
	for i, endpoint := range paths {
		if endpoint.node == "" {
			continue
		}
		n, err := resolveNode(nodes, endpoint.node)
		if err != nil {
			return err
		}
		if !n.Online {
			return fmt.Errorf("node %s is offline", n.Name)
		}
		paths[i].node = n.ID
		if clients[n.ID] == nil {
			conn, owner, err := dialCopy(ctx, admin, n.ID)
			if err != nil {
				return err
			}
			defer conn.Close()
			stop := context.AfterFunc(ctx, func() { conn.Close() })
			defer stop()
			client := base
			client.node, client.conn, client.fileOwner = n, conn, owner
			clients[n.ID] = &client
		}
	}
	to := paths[len(paths)-1]
	for _, from := range paths[:len(paths)-1] {
		if from.node == to.node {
			return fmt.Errorf("cp requires different source and destination endpoints")
		}
	}
	dest := clients[to.node]
	target, exists, err := dest.stat(to.path)
	if err != nil {
		return err
	}
	targetDirectory := exists && target.Type == "directory"
	if targetDirectory {
		to.path = target.Path
	}
	if len(paths) > 2 && !targetDirectory {
		return fmt.Errorf("multiple sources require an existing destination directory")
	}
	windowsTarget := to.node != "" && dest.node.Info.OS == "windows" || to.node == "" && os.PathSeparator == '\\'
	if !exists && (strings.HasSuffix(to.path, "/") || windowsTarget && strings.HasSuffix(to.path, "\\")) {
		return fmt.Errorf("destination directory does not exist: %s", to.path)
	}
	var failures []error
	for _, from := range paths[:len(paths)-1] {
		if ctx.Err() != nil {
			failures = append(failures, ctx.Err())
			break
		}
		origin := clients[from.node]
		source, exists, err := origin.stat(from.path)
		destination := to.path
		if err == nil && !exists {
			err = fmt.Errorf("source does not exist: %s", from.path)
		}
		if err == nil && targetDirectory {
			// Roots have no basename to append. Use an explicit new destination.
			name := source.Name
			if from.node == "" && filepath.Dir(source.Path) == source.Path {
				name = ""
			} else if from.node != "" && origin.node.Info.OS == "windows" {
				normalized := strings.TrimRight(strings.ReplaceAll(source.Path, "\\", "/"), "/")
				if strings.HasSuffix(normalized, ":") || strings.HasPrefix(normalized, "//") && strings.Count(strings.TrimPrefix(normalized, "//"), "/") == 1 {
					name = ""
				}
			}
			destination, err = dest.join(destination, name)
		}
		if err == nil {
			err = origin.tree(source, dest, destination)
		}
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", from.path, err))
		}
	}
	return errors.Join(failures...)
}
func (c *copyClient) tree(source files.Entry, dest *copyClient, to string) error {
	from := source.Path
	crossNode := c.node.ID != "" && dest.node.ID != ""
	if err := c.ctx.Err(); err != nil {
		return err
	}
	if source.Type != "file" && source.Type != "directory" {
		return fmt.Errorf("unsupported %s: %s", source.Type, from)
	}
	target, exists, err := dest.stat(to)
	if err != nil {
		return err
	}
	if source.Type == "file" {
		if exists && target.Type != "file" {
			return fmt.Errorf("destination is not a regular file: %s", to)
		}
		if exists {
			if err := c.confirm(to); err != nil {
				return err
			}
		}
		overwrite := exists || c.force
		if crossNode {
			_, err := c.relay(source, dest, to, overwrite, "")
			return err
		}
		if dest.node.ID == "" {
			return c.download(from, to, overwrite)
		}
		return dest.upload(from, to, overwrite)
	}
	if !c.recursive {
		return fmt.Errorf("directory %s requires -r", from)
	}
	if exists && target.Type != "directory" {
		return fmt.Errorf("cannot replace a file with a directory: %s", to)
	}
	if crossNode {
		if exists {
			return c.merge(source, dest, to)
		}
		_, err := c.relay(source, dest, to, false, "")
		return err
	}
	if !exists {
		if dest.node.ID == "" {
			err = os.Mkdir(to, 0755)
		} else {
			_, err = dest.file(files.Request{Op: "mkdir", Path: to}, nil, nil)
		}
		if err != nil {
			return err
		}
	}
	var failures []error
	copyChild := func(child files.Entry) {
		destination, err := dest.join(to, child.Name)
		if err == nil {
			err = c.tree(child, dest, destination)
		}
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", child.Path, err))
		}
	}
	if c.node.ID != "" {
		entries, err := c.list(from)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if err := c.ctx.Err(); err != nil {
				return err
			}
			copyChild(entry)
		}
	} else {
		entries, err := os.ReadDir(from)
		if err != nil {
			return err
		}
		for _, d := range entries {
			if c.ctx.Err() != nil {
				return c.ctx.Err()
			}
			child, _, err := c.stat(filepath.Join(from, d.Name()))
			if err != nil {
				failures = append(failures, err)
				continue
			}
			copyChild(child)
		}
	}
	if len(failures) == 0 {
		fmt.Fprintf(os.Stdout, "copied directory %s -> %s\n", from, to)
	}
	return errors.Join(failures...)
}

func (c *copyClient) list(directory string) ([]files.Entry, error) {
	var entries []files.Entry
	_, err := c.file(files.Request{Op: "list", Path: directory}, nil, func(_ files.Reply, body io.Reader) error {
		decoder := json.NewDecoder(body)
		for {
			var entry files.Entry
			if err := decoder.Decode(&entry); err != nil {
				if err == io.EOF {
					return nil
				}
				return err
			}
			entries = append(entries, entry)
		}
	})
	return entries, err
}

// Snapshot the source names before merging into an existing directory. Two
// Agents can mount the same storage under different paths. Listing during the
// merge could otherwise copy files that this operation has just created.
func (c *copyClient) merge(source files.Entry, dest *copyClient, target string) error {
	type item struct {
		entry files.Entry
		to    string
	}
	plan := []item{{source, target}}
	for i := 0; i < len(plan); i++ {
		parent := plan[i]
		if parent.entry.Type != "directory" {
			continue
		}
		children, err := c.list(parent.entry.Path)
		if err != nil {
			return err
		}
		for _, child := range children {
			if child.Type != "directory" && child.Type != "file" || child.LinkKind == "shortcut" || child.LinkKind == "symlink" {
				return fmt.Errorf("unsupported entry: %s", child.Path)
			}
			to, err := dest.join(parent.to, child.Name)
			if err != nil {
				return err
			}
			plan = append(plan, item{child, to})
		}
	}
	// A target can alias a source that we have not read yet, even when the
	// two Agents see different mount paths. Delay overwrites until all reads finish.
	type stagedFile struct {
		from, id string
	}
	var staged []stagedFile
	var failures []error
	for _, child := range plan[1:] {
		if err := c.ctx.Err(); err != nil {
			return err
		}
		if child.entry.Type == "directory" {
			_, err := dest.file(files.Request{Op: "mkdir", Path: child.to}, nil, nil)
			var failure *files.Failure
			if errors.As(err, &failure) && failure.Code == "exists" {
				entry, found, statErr := dest.stat(child.to)
				if statErr != nil {
					return statErr
				}
				if found && entry.Type == "directory" {
					continue
				}
			}
			if err != nil {
				return fmt.Errorf("%s: %w", child.to, err)
			}
			continue
		}
		upload, err := c.prepareMergedFile(child.entry, dest, child.to)
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", child.entry.Path, err))
		} else if upload != nil {
			staged = append(staged, stagedFile{child.entry.Path, upload.ID})
		}
	}
	for _, file := range staged {
		if err := c.ctx.Err(); err != nil {
			return err
		}
		reply, err := dest.file(files.Request{Op: "upload.commit", ID: file.id}, nil, nil)
		if err == nil && (reply.Upload == nil || reply.Upload.State != "completed") {
			err = errors.New("destination did not confirm the copy")
		}
		if err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", file.from, err))
			continue
		}
		c.printRelay(file.from, dest, files.Reply{Path: reply.Upload.Path, Size: reply.Upload.Size})
	}
	return errors.Join(failures...)
}

func (c *copyClient) prepareMergedFile(source files.Entry, dest *copyClient, target string) (*files.Upload, error) {
	entry, exists, err := dest.stat(target)
	if err != nil {
		return nil, err
	}
	if !exists {
		_, err := c.relay(source, dest, target, false, "")
		return nil, err
	}
	if entry.Type != "file" || source.Size == nil {
		return nil, fmt.Errorf("cannot overwrite %s with a regular file", target)
	}
	if err := c.confirm(target); err != nil {
		return nil, err
	}
	reply, err := dest.file(files.Request{Op: "upload.begin", Upload: &files.UploadRequest{Path: target, Size: *source.Size, Overwrite: true}}, nil, nil)
	if err != nil {
		return nil, err
	}
	u := reply.Upload
	if u == nil || u.ID == "" {
		return nil, errors.New("missing upload ID")
	}
	if _, err := c.relay(source, dest, target, true, u.ID); err != nil {
		if c.ctx.Err() == nil {
			_, cleanupErr := dest.file(files.Request{Op: "upload.cancel", ID: u.ID}, nil, nil)
			err = errors.Join(err, cleanupErr)
		}
		return nil, err
	}
	return u, nil
}

type copyProgress struct {
	name         string
	total, bytes int64
	start, last  time.Time
}

func (p *copyProgress) show(done bool) {
	now := time.Now()
	if !done && now.Sub(p.last) < 250*time.Millisecond {
		return
	}
	p.last = now
	state := "copying"
	if done {
		state = "completed"
	}
	seconds := now.Sub(p.start).Seconds()
	fmt.Fprintf(os.Stderr, "%s: %d/%d bytes %.0f B/s %s\n", p.name, p.bytes, p.total, float64(p.bytes)/seconds, state)
}
func (c *copyClient) upload(from, to string, overwrite bool) (err error) {
	f, err := os.Open(from)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	reply, err := c.file(files.Request{Op: "upload.begin", Upload: &files.UploadRequest{Path: to, Size: info.Size(), Overwrite: overwrite}}, nil, nil)
	if err != nil {
		return err
	}
	if reply.Upload == nil || reply.Upload.ID == "" {
		return errors.New("missing upload ID")
	}
	id := reply.Upload.ID
	defer func() {
		if err != nil && c.ctx.Err() == nil {
			_, cleanupErr := c.file(files.Request{Op: "upload.cancel", ID: id}, nil, nil)
			err = errors.Join(err, cleanupErr)
		}
	}()
	progress := copyProgress{name: from, total: info.Size(), start: time.Now()}
	progress.show(false)
	for offset := int64(0); offset < info.Size(); {
		length := min(int64(files.UploadChunk), info.Size()-offset)
		reply, err = c.file(files.Request{Op: "upload.write", ID: id, Offset: offset, Length: length}, io.NewSectionReader(f, offset, length), nil)
		if err != nil {
			return err
		}
		if reply.Upload == nil || reply.Upload.Offset != offset+length {
			return fmt.Errorf("device did not acknowledge offset %d", offset+length)
		}
		offset = reply.Upload.Offset
		progress.bytes = offset
		progress.show(false)
	}
	reply, err = c.file(files.Request{Op: "upload.commit", ID: id}, nil, nil)
	if err != nil {
		return err
	}
	if reply.Upload == nil || reply.Upload.State != "completed" {
		return errors.New("device did not confirm upload completion")
	}
	progress.show(true)
	fmt.Fprintf(os.Stdout, "copied %s -> %s:%s\n", from, c.node.Name, to)
	return nil
}

type progressWriter struct {
	io.Writer
	progress *copyProgress
}

func (w progressWriter) Write(b []byte) (int, error) {
	n, err := w.Writer.Write(b)
	w.progress.bytes += int64(n)
	w.progress.show(false)
	return n, err
}
func (c *copyClient) download(from, to string, overwrite bool) (err error) {
	_, err = c.file(files.Request{Op: "read", Path: from}, nil, func(reply files.Reply, body io.Reader) error {
		return c.saveDownload(from, to, overwrite, reply.Length, body)
	})
	return err
}

func (c *copyClient) saveDownload(from, to string, overwrite bool, length int64, body io.Reader) (err error) {
	f, err := os.CreateTemp(filepath.Dir(to), ".probex-cp-*")
	if err != nil {
		return err
	}
	temporary := f.Name()
	defer func() {
		if f != nil {
			err = errors.Join(err, f.Close())
		}
		if temporary != "" {
			err = errors.Join(err, os.Remove(temporary))
		}
	}()
	progress := copyProgress{name: from, total: length, start: time.Now()}
	progress.show(false)
	if _, err := io.CopyN(progressWriter{f, &progress}, body, length); err != nil {
		return err
	}
	if err := c.ctx.Err(); err != nil {
		return err
	}
	mode := os.FileMode(0600)
	if info, e := os.Lstat(to); e == nil {
		if !overwrite {
			return fmt.Errorf("destination appeared during copy: %s", to)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("destination is not a regular file: %s", to)
		}
		mode = info.Mode().Perm()
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	}
	if err := f.Chmod(mode); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	closeErr := f.Close()
	f = nil
	if closeErr != nil {
		return closeErr
	}
	if overwrite {
		if err := os.Rename(temporary, to); err != nil {
			return err
		}
		temporary = ""
	} else if err := os.Link(temporary, to); err != nil {
		return fmt.Errorf("publish download: %w", err)
	}
	progress.show(true)
	fmt.Fprintf(os.Stdout, "copied %s:%s -> %s\n", c.node.Name, from, to)
	return nil
}
