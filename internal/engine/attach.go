package engine

// Owner: workstream A.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/websocket"

	"github.com/ironpark/gvx-desktop/internal/netx"
)

const (
	streamContentTypeRaw = "application/vnd.docker.raw-stream"
	streamContentTypeMux = "application/vnd.docker.multiplexed-stream"
)

// ---- logs ----

func (e *Engine) containerLogs(w http.ResponseWriter, r *http.Request) {
	c, err := e.streamLookup(r.PathValue("id"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	wantStdout := queryBool(r, "stdout")
	wantStderr := queryBool(r, "stderr")
	if !wantStdout && !wantStderr {
		writeError(w, r, errInvalid("You must choose at least one stream"))
		return
	}
	follow := queryBool(r, "follow")
	timestamps := queryBool(r, "timestamps")

	tailN := -1
	if ts := strings.TrimSpace(r.URL.Query().Get("tail")); ts != "" && !strings.EqualFold(ts, "all") {
		if n, perr := strconv.Atoi(ts); perr == nil && n >= 0 {
			tailN = n
		}
	}
	since, err := logsParseTime(r.URL.Query().Get("since"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	until, err := logsParseTime(r.URL.Query().Get("until"))
	if err != nil {
		writeError(w, r, err)
		return
	}

	tty := c.Config.Tty
	wantEntry := func(ent logsEntry) bool {
		if !tty {
			if ent.Stream == "stdout" && !wantStdout {
				return false
			}
			if ent.Stream == "stderr" && !wantStderr {
				return false
			}
		}
		if !since.IsZero() && ent.Time.Before(since) {
			return false
		}
		if !until.IsZero() && ent.Time.After(until) {
			return false
		}
		return true
	}

	hist, sub, unsub := e.streamReadAndSubscribe(c.ID, follow)
	defer func() { unsub() }()

	ct := streamContentTypeMux
	if tty {
		ct = streamContentTypeRaw
	}
	w.Header().Set("Content-Type", ct)
	w.WriteHeader(http.StatusOK)
	fl, _ := w.(http.Flusher)
	if fl != nil {
		fl.Flush()
	}

	atStart := map[string]bool{"stdout": true, "stderr": true}
	writeEntry := func(ent logsEntry) error {
		key := ent.Stream
		if tty {
			key = "stdout"
		}
		payload := []byte(ent.Log)
		if timestamps && atStart[key] {
			prefix := ent.Time.UTC().Format(time.RFC3339Nano) + " "
			buf := make([]byte, len(prefix)+len(payload))
			copy(buf, prefix)
			copy(buf[len(prefix):], payload)
			payload = buf
		}
		atStart[key] = strings.HasSuffix(ent.Log, "\n")
		if tty {
			_, err := w.Write(payload)
			return err
		}
		var stream byte = 1
		if ent.Stream == "stderr" {
			stream = 2
		}
		return streamWriteMuxFrame(w, stream, payload)
	}

	filtered := make([]logsEntry, 0, len(hist))
	for _, ent := range hist {
		if wantEntry(ent) {
			filtered = append(filtered, ent)
		}
	}
	for _, ent := range logsTailEntries(filtered, tailN) {
		if err := writeEntry(ent); err != nil {
			return
		}
	}
	if fl != nil {
		fl.Flush()
	}
	if !follow {
		return
	}
	if !until.IsZero() && !time.Now().Before(until) {
		return
	}

	// If the container is not active now, drain any buffered entries and finish.
	cur, err := e.streamLookup(c.ID)
	if err != nil || (cur.State.Status != StatusRunning && cur.State.Status != StatusRestarting) {
		batch, _ := sub.drain()
		for _, ent := range batch {
			if wantEntry(ent) {
				if err := writeEntry(ent); err != nil {
					return
				}
				if fl != nil {
					fl.Flush()
				}
			}
		}
		return
	}

	var untilCh <-chan time.Time
	if !until.IsZero() {
		timer := time.NewTimer(time.Until(until))
		defer timer.Stop()
		untilCh = timer.C
	}
	seenRestartCount := c.RestartCount
	stopAfterDrain := false
	for {
		batch, eof := sub.drain()
		if len(batch) > 0 {
			for _, ent := range batch {
				if !until.IsZero() && ent.Time.After(until) {
					return
				}
				if !wantEntry(ent) {
					continue
				}
				if err := writeEntry(ent); err != nil {
					return
				}
			}
			if fl != nil {
				fl.Flush()
			}
			continue
		}
		if stopAfterDrain {
			return
		}
		if eof {
			if !e.isOpen() {
				return
			}
			cur, err := e.streamLookup(c.ID)
			if err != nil {
				return
			}
			restarted := cur.State.Status == StatusRestarting ||
				(cur.State.Status == StatusRunning && cur.RestartCount > seenRestartCount)
			if !restarted {
				return
			}
			seenRestartCount = cur.RestartCount
			// Re-subscribe preserving sub.cursor so entries emitted between the
			// previous drain/EOF and re-subscription are never lost.
			lastCursor := sub.cursor
			prevCS := sub.cs
			unsub()
			sub, unsub = e.streamResubscribe(c.ID, lastCursor, prevCS)
			if sub == nil {
				return
			}
			if cur.State.Status == StatusRunning {
				continue
			}
		waitRestart:
			for {
				ch := e.changes()
				cur, err = e.streamLookup(c.ID)
				if err != nil {
					stopAfterDrain = true
					break waitRestart
				}
				if cur.RestartCount > seenRestartCount {
					seenRestartCount = cur.RestartCount
				}
				if cur.State.Status == StatusRunning {
					break waitRestart
				}
				if cur.State.Status != StatusRestarting {
					// Container exited/stopped before or after a fast restart;
					// return to the outer loop to drain any buffered entries first.
					stopAfterDrain = true
					break waitRestart
				}
				select {
				case <-r.Context().Done():
					return
				case <-untilCh:
					return
				case <-sub.notify:
					break waitRestart
				case <-ch:
				}
			}
			continue
		}
		select {
		case <-r.Context().Done():
			return
		case <-untilCh:
			return
		case <-sub.notify:
		}
	}
}

// ---- attach ----

func (e *Engine) containerAttach(w http.ResponseWriter, r *http.Request) {
	c, err := e.streamLookup(r.PathValue("id"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	wantStream := queryBool(r, "stream")
	wantLogs := queryBool(r, "logs")
	wantStdin := queryBool(r, "stdin")
	wantStdout := queryBool(r, "stdout")
	wantStderr := queryBool(r, "stderr")

	var detachSeq []byte
	if c.Config.Tty {
		rawDetach := r.URL.Query().Get("detachKeys")
		if rawDetach == "" {
			detachSeq = []byte{16, 17} // ctrl-p, ctrl-q
		} else {
			detachSeq, err = attachParseDetachKeys(rawDetach)
			if err != nil {
				writeError(w, r, err)
				return
			}
		}
	}

	// Subscribe before writing response headers so an attach-before-start
	// (docker run) cannot miss the start of the container's output.
	var (
		hist  []logsEntry
		sub   *streamSub
		unsub = func() {}
	)
	if wantLogs || wantStream {
		hist, sub, unsub = e.streamReadAndSubscribe(c.ID, wantStream)
	}
	defer unsub()

	conn, rw, _, hijacked, err := hijackStream(w, r, c.Config.Tty)
	if err != nil {
		if !hijacked {
			writeError(w, r, err)
		}
		return
	}
	defer func() { netx.GracefulCloseConn(conn, rw.Reader) }()

	tty := c.Config.Tty

	writeOut := func(ent logsEntry) error {
		if tty {
			if !wantStdout && !wantStderr {
				return nil
			}
			_, err := conn.Write([]byte(ent.Log))
			return err
		}
		if ent.Stream == "stdout" {
			if !wantStdout {
				return nil
			}
			return streamWriteMuxFrame(conn, 1, []byte(ent.Log))
		}
		if !wantStderr {
			return nil
		}
		return streamWriteMuxFrame(conn, 2, []byte(ent.Log))
	}

	if wantLogs {
		for _, ent := range hist {
			if err := writeOut(ent); err != nil {
				return
			}
		}
	}
	if !wantStream || sub == nil {
		netx.CloseWrite(conn)
		return
	}

	done := make(chan struct{})
	var closeDone sync.Once
	stop := func() {
		closeDone.Do(func() {
			close(done)
			// Unblock any pending read on conn.
			_ = conn.SetReadDeadline(time.Now())
		})
	}

	cs := e.streamGetOrCreate(c.ID)

	var wg sync.WaitGroup
	// Output pump: container -> client.
	wg.Go(func() {
		defer func() {
			netx.CloseWrite(conn)
			stop()
		}()
		for {
			batch, eof := sub.drain()
			if len(batch) > 0 {
				for _, ent := range batch {
					if err := writeOut(ent); err != nil {
						return
					}
				}
				continue
			}
			if eof {
				return
			}
			select {
			case <-done:
				return
			case <-sub.notify:
			}
		}
	})

	// Input pump / peer-close watcher: only copy stdin when requested AND the
	// container has OpenStdin (otherwise a docker attach to a `run -d`
	// container would block forever waiting for a stdin writer). Either way,
	// detect peer hangup so a disconnected client on a silent container never
	// leaks the connection, streamSub, or goroutines.
	if wantStdin && c.Config.OpenStdin {
		wg.Go(func() {
			var stdinW io.Writer
			ensureStdin := func() io.Writer {
				if stdinW != nil {
					return stdinW
				}
				stdinW = e.attachWaitForStdin(c.ID, cs, done)
				return stdinW
			}
			runHijackStdin(hijackStdinConfig{
				conn:      conn,
				br:        rw.Reader,
				detachSeq: detachSeq,
				done:      done,
				writeSink: func(p []byte) error {
					w := ensureStdin()
					if w == nil {
						return io.ErrClosedPipe
					}
					_, err := w.Write(p)
					return err
				},
				onEOF: func() {
					if c.Config.StdinOnce {
						// If EOF arrived before the container started, wait for the
						// run so CloseStdin reaches the guest.
						if ensureStdin() != nil {
							_ = e.ctrCloseStdin(c.ID)
						}
					}
				},
				onDetach:    stop,
				onPeerClose: stop,
			})
		})
	} else {
		wg.Go(func() {
			if netx.WaitPeerClose(conn, done) {
				stop()
			}
		})
	}

	wg.Wait()
}

// containerAttachWS serves GET /containers/{id}/attach/ws, streaming raw
// container output in binary WebSocket frames (no 8-byte multiplex header,
// matching Docker Engine) and forwarding incoming frames to container stdin.
func (e *Engine) containerAttachWS(w http.ResponseWriter, r *http.Request) {
	c, err := e.streamLookup(r.PathValue("id"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	wantStream := queryBool(r, "stream")
	wantLogs := queryBool(r, "logs")
	wantStdin := queryBool(r, "stdin")
	wantStdout := queryBool(r, "stdout")
	wantStderr := queryBool(r, "stderr")

	var detachSeq []byte
	if c.Config.Tty {
		rawDetach := r.URL.Query().Get("detachKeys")
		if rawDetach == "" {
			detachSeq = []byte{16, 17} // ctrl-p, ctrl-q
		} else {
			detachSeq, err = attachParseDetachKeys(rawDetach)
			if err != nil {
				writeError(w, r, err)
				return
			}
		}
	}

	// Subscribe before the WebSocket upgrade so attach-before-start cannot miss
	// the start of the container's output.
	var (
		hist  []logsEntry
		sub   *streamSub
		unsub = func() {}
	)
	if wantLogs || wantStream {
		hist, sub, unsub = e.streamReadAndSubscribe(c.ID, wantStream)
	}
	defer unsub()

	tty := c.Config.Tty
	wsSrv := websocket.Server{
		// Docker clients and SDKs frequently omit Origin or connect over Unix
		// sockets; accept the upgrade regardless of Origin like Docker Engine.
		Handshake: func(*websocket.Config, *http.Request) error { return nil },
		Handler: func(ws *websocket.Conn) {
			defer ws.Close()
			ws.PayloadType = websocket.BinaryFrame

			writeOut := func(ent logsEntry) error {
				if len(ent.Log) == 0 {
					return nil
				}
				if tty {
					if !wantStdout && !wantStderr {
						return nil
					}
				} else if ent.Stream == "stdout" {
					if !wantStdout {
						return nil
					}
				} else {
					if !wantStderr {
						return nil
					}
				}
				_, err := ws.Write([]byte(ent.Log))
				return err
			}

			if wantLogs {
				for _, ent := range hist {
					if err := writeOut(ent); err != nil {
						return
					}
				}
			}
			if !wantStream || sub == nil {
				return
			}

			done := make(chan struct{})
			var closeDone sync.Once
			stop := func() {
				closeDone.Do(func() {
					close(done)
					_ = ws.SetReadDeadline(time.Now())
					_ = ws.SetWriteDeadline(time.Now())
				})
			}

			cs := e.streamGetOrCreate(c.ID)

			var wg sync.WaitGroup
			// Output pump: container -> WebSocket client.
			wg.Go(func() {
				defer stop()
				for {
					batch, eof := sub.drain()
					if len(batch) > 0 {
						for _, ent := range batch {
							if err := writeOut(ent); err != nil {
								return
							}
						}
						continue
					}
					if eof {
						return
					}
					select {
					case <-done:
						return
					case <-sub.notify:
					}
				}
			})

			// Input pump / disconnect watcher: WebSocket client -> container stdin.
			// Always read from ws even when stdin is disabled so incoming ping
			// frames are answered and client close frames terminate promptly.
			wg.Go(func() {
				defer stop()
				var (
					stdinW     io.Writer
					sinkClosed bool
					scanner    = detachScanner{seq: detachSeq}
					buf        = make([]byte, 32*1024)
				)
				forwardStdin := wantStdin && c.Config.OpenStdin
				ensureStdin := func() io.Writer {
					if stdinW != nil {
						return stdinW
					}
					stdinW = e.attachWaitForStdin(c.ID, cs, done)
					return stdinW
				}
				writeData := func(p []byte) {
					if !forwardStdin || sinkClosed || len(p) == 0 {
						return
					}
					w := ensureStdin()
					if w == nil {
						sinkClosed = true
						return
					}
					if _, err := w.Write(p); err != nil {
						sinkClosed = true
					}
				}
				for {
					n, err := ws.Read(buf)
					if n > 0 && forwardStdin {
						out, detached := scanner.feed(buf[:n])
						writeData(out)
						if detached {
							return
						}
					}
					if err != nil {
						if errors.Is(err, io.EOF) && forwardStdin {
							writeData(scanner.flush())
							if !sinkClosed && c.Config.StdinOnce && ensureStdin() != nil {
								_ = e.ctrCloseStdin(c.ID)
							}
						}
						return
					}
				}
			})

			wg.Wait()
		},
	}
	wsSrv.ServeHTTP(w, r)
}

// detachScanner matches a Docker detach key sequence across arbitrary read
// boundaries, returning any non-matching bytes to forward and whether the full
// sequence was matched.
type detachScanner struct {
	seq     []byte
	matched int
}

func (s *detachScanner) feed(chunk []byte) (out []byte, detached bool) {
	if len(s.seq) == 0 {
		return chunk, false
	}
	for _, b := range chunk {
		if b == s.seq[s.matched] {
			s.matched++
			if s.matched == len(s.seq) {
				s.matched = 0
				return out, true
			}
			continue
		}
		if s.matched > 0 {
			out = append(out, s.seq[:s.matched]...)
			s.matched = 0
			if b == s.seq[0] {
				s.matched = 1
				continue
			}
		}
		out = append(out, b)
	}
	return out, false
}

func (s *detachScanner) flush() []byte {
	if s.matched == 0 {
		return nil
	}
	out := s.seq[:s.matched]
	s.matched = 0
	return out
}

// hijackStdinConfig configures the two-phase hijacked stdin state machine
// shared by container attach and exec start:
//   - Phase 1: read client bytes, scan for detachSeq, and forward to writeSink.
//   - Phase 2: once EOF arrives or writeSink fails (e.g. guest closed stdin),
//     watch for remote peer full-close via netx.WaitPeerClose so silent streams
//     never leak when the client disconnects.
type hijackStdinConfig struct {
	conn        net.Conn
	br          *bufio.Reader
	detachSeq   []byte
	done        <-chan struct{}
	writeSink   func([]byte) error
	onEOF       func()
	onDetach    func()
	onPeerClose func()
}

func runHijackStdin(cfg hijackStdinConfig) {
	var (
		scanner    = detachScanner{seq: cfg.detachSeq}
		sinkClosed bool
		buf        = make([]byte, 32*1024)
	)
	writeData := func(p []byte) {
		if sinkClosed || len(p) == 0 {
			return
		}
		if cfg.writeSink(p) != nil {
			// Guest closed stdin (e.g. broken pipe) while stdout may still run.
			// Stop forwarding stdin but keep reading so TTY detachKeys, EOF
			// half-close, and abrupt disconnects are still detected on every OS.
			sinkClosed = true
		}
	}
	watchPeerClose := func() {
		if netx.WaitPeerClose(cfg.conn, cfg.done) && cfg.onPeerClose != nil {
			cfg.onPeerClose()
		}
	}

	for {
		n, err := cfg.br.Read(buf)
		if n > 0 {
			out, detached := scanner.feed(buf[:n])
			writeData(out)
			if detached {
				if cfg.onDetach != nil {
					cfg.onDetach()
				}
				return
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				writeData(scanner.flush())
				if !sinkClosed && cfg.onEOF != nil {
					cfg.onEOF()
				}
				watchPeerClose()
				return
			}
			select {
			case <-cfg.done:
			default:
				if cfg.onPeerClose != nil {
					cfg.onPeerClose()
				}
			}
			return
		}
	}
}

func (e *Engine) attachWaitForStdin(id string, cs *streamContainer, done <-chan struct{}) io.Writer {
	for {
		var stateCh <-chan struct{}
		if cs != nil {
			stateCh = cs.stateChanges()
		}
		changeCh := e.changes()
		if w := e.ctrStdin(id); w != nil {
			return w
		}
		if !e.isOpen() {
			return nil
		}
		if _, err := e.streamLookup(id); err != nil {
			return nil
		}
		select {
		case <-done:
			return nil
		case <-stateCh:
		case <-changeCh:
		}
	}
}

// hijackStream hijacks w and writes the Docker stream response header
// (101 UPGRADED with Upgrade: tcp, else 200 OK) with the raw or multiplexed
// content type. Shared by containerAttach and execStart. The hijacked return
// reports whether w has already been hijacked (in which case callers must not
// write an HTTP error response to w).
func hijackStream(w http.ResponseWriter, r *http.Request, tty bool) (net.Conn, *bufio.ReadWriter, bool, bool, error) {
	rc := http.NewResponseController(w)
	conn, rw, err := rc.Hijack()
	if err != nil {
		return nil, nil, false, false, fmt.Errorf("hijack failed: %w", err)
	}
	multiplex := !tty
	ct := streamContentTypeRaw
	if multiplex && versionAtLeast(requestVersion(r), "1.42") {
		ct = streamContentTypeMux
	}
	upgraded := strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "tcp")
	common := "Api-Version: " + APIVersion + "\r\nOstype: linux\r\nDocker-Experimental: true\r\n"
	var head string
	if upgraded {
		head = "HTTP/1.1 101 UPGRADED\r\nContent-Type: " + ct + "\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n" + common + "\r\n"
	} else {
		head = "HTTP/1.1 200 OK\r\nContent-Type: " + ct + "\r\n" + common + "\r\n"
	}
	if _, err := conn.Write([]byte(head)); err != nil {
		_ = conn.Close()
		return nil, nil, false, true, err
	}
	return conn, rw, multiplex, true, nil
}

// attachParseDetachKeys parses a comma-separated Docker detach key sequence
// (such as "ctrl-p,ctrl-q") into its raw bytes.
func attachParseDetachKeys(raw string) ([]byte, error) {
	parts := strings.Split(raw, ",")
	out := make([]byte, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			return nil, errInvalid("invalid detach keys: %q", raw)
		}
		if len(p) == 1 {
			out = append(out, p[0])
			continue
		}
		lower := strings.ToLower(p)
		rest, ok := strings.CutPrefix(lower, "ctrl-")
		if !ok || len(rest) != 1 {
			return nil, errInvalid("invalid detach key: %q", p)
		}
		b := rest[0]
		switch {
		case b >= 'a' && b <= 'z':
			out = append(out, b-'a'+1)
		case b == '@':
			out = append(out, 0)
		case b == '[':
			out = append(out, 27)
		case b == '\\':
			out = append(out, 28)
		case b == ']':
			out = append(out, 29)
		case b == '^':
			out = append(out, 30)
		case b == '_':
			out = append(out, 31)
		default:
			return nil, errInvalid("invalid detach key: %q", p)
		}
	}
	return out, nil
}

// ---- wait ----

type streamWaitResponse struct {
	StatusCode int              `json:"StatusCode"`
	Error      *streamWaitError `json:"Error"`
}

type streamWaitError struct {
	Message string `json:"Message"`
}

func (e *Engine) containerWait(w http.ResponseWriter, r *http.Request) {
	cond := strings.TrimSpace(r.URL.Query().Get("condition"))
	if cond == "" {
		cond = "not-running"
	}
	switch cond {
	case "not-running", "next-exit", "removed":
	default:
		writeError(w, r, errInvalid("invalid condition: %q", cond))
		return
	}

	c, err := e.streamLookup(r.PathValue("id"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	id := c.ID
	startExits := c.State.Exits
	startStreamRec, _ := e.streamLastExit(id)
	lastCode := c.State.ExitCode
	lastErr := c.State.Error
	seenExit := false
	autoRemove := c.HostConfig.AutoRemove

	// Flush the 200 header immediately: the docker CLI calls wait before start
	// and waits for the response header before starting the container.
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	fl, _ := w.(http.Flusher)
	if fl != nil {
		fl.Flush()
	}

	respond := func(code int, msg string) {
		resp := streamWaitResponse{StatusCode: code}
		if msg != "" {
			resp.Error = &streamWaitError{Message: msg}
		}
		var buf bytes.Buffer
		_ = json.NewEncoder(&buf).Encode(resp)
		_, _ = w.Write(buf.Bytes())
		if fl != nil {
			fl.Flush()
		}
	}

	resolveRemovedCode := func() int {
		if seenExit {
			return lastCode
		}
		if rec, ok := e.streamLastExit(id); ok && rec.exits > startStreamRec.exits {
			return rec.code
		}
		if !autoRemove {
			return lastCode
		}
		// AutoRemove deletes the record inside containerEvent right before
		// streamsEvent records the exit code on the same goroutine; wait
		// briefly for streamsEvent to land if it has not yet.
		deadline := time.NewTimer(100 * time.Millisecond)
		defer deadline.Stop()
		for {
			ch := e.changes()
			if rec, ok := e.streamLastExit(id); ok && rec.exits > startStreamRec.exits {
				return rec.code
			}
			select {
			case <-r.Context().Done():
				return lastCode
			case <-deadline.C:
				return lastCode
			case <-ch:
			}
		}
	}

	for {
		ch := e.changes()
		cur, err := e.streamLookup(id)
		if err != nil {
			// Container was removed.
			respond(resolveRemovedCode(), lastErr)
			return
		}
		lastCode = cur.State.ExitCode
		lastErr = cur.State.Error
		if cur.State.Exits > startExits {
			seenExit = true
		}

		switch cond {
		case "not-running":
			if !cur.State.Running() {
				respond(lastCode, lastErr)
				return
			}
		case "next-exit":
			if cur.State.Exits > startExits {
				respond(lastCode, lastErr)
				return
			}
		case "removed":
			// Wait until streamLookup returns 404.
		}

		if !e.isOpen() {
			respond(lastCode, lastErr)
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-ch:
		}
	}
}

// ---- resize ----

func (e *Engine) containerResize(w http.ResponseWriter, r *http.Request) {
	c, err := e.streamLookup(r.PathValue("id"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	h, err := queryInt(r, "h", 0)
	if err != nil || h < 0 || h > 65535 {
		writeError(w, r, errInvalid("invalid height"))
		return
	}
	width, err := queryInt(r, "w", 0)
	if err != nil || width < 0 || width > 65535 {
		writeError(w, r, errInvalid("invalid width"))
		return
	}
	if !c.State.Running() {
		writeError(w, r, errConflict("Container %s is not running", c.ID))
		return
	}
	if !c.Config.Tty {
		w.WriteHeader(http.StatusOK)
		return
	}
	if err := e.ctrResize(c, uint16(h), uint16(width)); err != nil {
		writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusOK)
}
