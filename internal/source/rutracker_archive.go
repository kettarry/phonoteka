package source

import (
	"context"
	"errors"
	"io"
	"os/exec"
)

// A damaged archive must fail the import even if tar emitted valid rows before exiting.
func ImportRuTrackerArchive(ctx context.Context, archive, output, name, digest string) (int, error) {
	bin, err := exec.LookPath("bsdtar")
	if err != nil {
		bin = "tar"
	}
	procCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(procCtx, bin, "-xOf", archive, "--", "category_33.csv")
	stream, sink := io.Pipe()
	cmd.Stdout = &catalogCSVWriter{out: sink, remaining: 512 << 20}
	done := make(chan struct{})
	go func() {
		err := cmd.Run()
		if err != nil {
			err = errors.New("не удалось распаковать раздел аудиокниг")
		}
		sink.CloseWithError(err)
		close(done)
	}()
	count, err := importRuTrackerCatalog(ctx, output, name, digest, []io.Reader{stream})
	cancel()
	stream.Close()
	<-done
	return count, err
}

type catalogCSVWriter struct {
	out       io.Writer
	remaining int64
}

func (w *catalogCSVWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > w.remaining {
		return 0, errors.New("раздел аудиокниг превышает допустимый размер")
	}
	n, err := w.out.Write(p)
	w.remaining -= int64(n)
	return n, err
}
