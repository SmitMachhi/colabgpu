// shell.go attaches an interactive PTY terminal to a Colab runtime over /terminals/websocket.
package colab

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"
)

// RunShell opens a remote Jupyter terminal and bridges stdin/stdout and resize events until closed.
func RunShell(ctx context.Context, client *http.Client, conn ConnectionInfo, in io.Reader, out io.Writer, sizeFn func() (int, int)) error {
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second, Transport: envTransport()}
	}
	termName, err := createTerminal(ctx, client, conn)
	if err != nil {
		return err
	}
	ws, err := DialTerminalWS(ctx, conn, termName)
	if err != nil {
		return err
	}
	defer ws.Close()

	done := make(chan struct{})
	defer close(done)

	ws.SetReadIdle(90 * time.Second)
	go ws.StartPingLoop(done, 30*time.Second)

	lastCols, lastRows := 0, 0
	if sizeFn != nil {
		lastCols, lastRows = sizeFn()
		_ = sendResize(ws, lastRows, lastCols)
		go watchShellResize(done, ws, sizeFn, lastCols, lastRows)
	}
	go forwardShellStdin(ctx, done, ws, in)
	return readShellOutput(ctx, ws, out)
}

func sendResize(ws *WSConn, rows, cols int) error {
	if rows <= 0 || cols <= 0 {
		return nil
	}
	msg, _ := json.Marshal([]any{"set_size", rows, cols})
	return ws.WriteText(msg)
}

func watchShellResize(done <-chan struct{}, ws *WSConn, sizeFn func() (int, int), lastCols, lastRows int) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-done:
			return
		case <-tick.C:
			cols, rows := sizeFn()
			if cols != lastCols || rows != lastRows {
				lastCols, lastRows = cols, rows
				_ = sendResize(ws, rows, cols)
			}
		}
	}
}

func forwardShellStdin(ctx context.Context, done <-chan struct{}, ws *WSConn, in io.Reader) {
	if in == nil {
		return
	}
	buf := make([]byte, 4096)
	for {
		n, err := in.Read(buf)
		if n > 0 {
			msg, _ := json.Marshal([]string{"stdin", string(buf[:n])})
			if werr := ws.WriteText(msg); werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
		select {
		case <-done:
			return
		case <-ctx.Done():
			return
		default:
		}
	}
}

func readShellOutput(ctx context.Context, ws *WSConn, out io.Writer) error {
	go func() {
		<-ctx.Done()
		_ = ws.WriteClose()
		_ = ws.Close()
	}()
	for {
		raw, err := ws.ReadText()
		if err != nil {
			if err == io.EOF || ctx.Err() != nil {
				return nil
			}
			return err
		}
		var msg []any
		if json.Unmarshal(raw, &msg) != nil || len(msg) == 0 {
			continue
		}
		kind, _ := msg[0].(string)
		switch kind {
		case "stdout":
			if len(msg) > 1 && out != nil {
				if text, ok := msg[1].(string); ok {
					_, _ = io.WriteString(out, text)
				}
			}
		case "disconnect":
			_ = ws.WriteClose()
			return nil
		}
	}
}
