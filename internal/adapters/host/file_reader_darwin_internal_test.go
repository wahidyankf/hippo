//go:build darwin

package host

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"
	"time"
)

func TestDarwinFIFOCommandHasFixedPrivateBoundary(t *testing.T) {
	t.Parallel()

	var output bytes.Buffer
	command := newDarwinFIFOCommand(t.Context(), "/absolute/evidence", &output)
	if command.Path != "/bin/cat" || !reflect.DeepEqual(command.Args, []string{"/bin/cat", "--", "/absolute/evidence"}) || command.Stdout != &output || command.Stderr != io.Discard || command.Stdin != nil || len(command.ExtraFiles) != 0 || command.Env != nil || command.Cancel == nil {
		t.Fatalf("reader command lost fixed executable/operand/private-stream ownership")
	}
}

// writeWhenReaderOpens writes payload to the named pipe once a reader opens it. It polls the open instead of blocking
// in it, so closing stop ends the writer even when no reader ever comes.
func writeWhenReaderOpens(path string, payload []byte, stop <-chan struct{}) error {
	for {
		writer, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		if err == nil {
			_, writeErr := writer.Write(payload)
			return errors.Join(writeErr, writer.Close())
		}
		if !errors.Is(err, syscall.ENXIO) {
			return err
		}
		select {
		case <-stop:
			return errors.New("no reader opened the pipe")
		case <-time.After(time.Millisecond):
		}
	}
}

// TestDarwinFIFOReadsWhatTheWriterSends proves the fixed reader command returns every byte a writer puts into a real
// named pipe, and that the writer finishes with no error.
func TestDarwinFIFOReadsWhatTheWriterSends(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "evidence")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	payload := []byte("fifo evidence\n")
	stop := make(chan struct{})
	written := make(chan error, 1)
	go func() { written <- writeWhenReaderOpens(path, payload, stop) }()
	data, err := readDarwinFIFO(t.Context(), path)
	close(stop)
	writeErr := <-written
	if err != nil {
		t.Fatalf("readDarwinFIFO = %v, want the writer's bytes", err)
	}
	if writeErr != nil {
		t.Fatalf("writer = %v, want nil", writeErr)
	}
	if !bytes.Equal(data, payload) {
		t.Fatalf("readDarwinFIFO = %q, want %q", data, payload)
	}
}
