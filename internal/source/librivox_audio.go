package source

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"
)

// WriteAudio streams a ZIP or M4B linked from a verified LibriVox card.
// The shared adapter's redirect policy confines each request to archive.org.
func (a *LibriVox) WriteAudio(ctx context.Context, address string, dst *os.File) error {
	if !allowedURL(address, "archive.org") {
		return publicError("Недопустимый адрес загрузки LibriVox.")
	}
	u, _ := url.Parse(address)
	ext := strings.ToLower(path.Ext(u.Path))
	if ext != ".zip" && ext != ".m4b" {
		return publicError("LibriVox предложил неизвестный формат файла.")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return publicError("Недопустимый адрес загрузки LibriVox.")
	}
	req.Header.Set("User-Agent", "MediaSearch/1.0")
	client := *a.client
	client.Timeout = 2 * time.Hour // Large recordings may take much longer than a catalog request.
	resp, err := client.Do(req)
	if err != nil {
		return publicError("Не удалось загрузить аудиокнигу. Проверьте подключение.")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return publicError("Архив не вернул файл. Повторите поиск.")
	}
	reader := bufio.NewReader(resp.Body)
	header, _ := reader.Peek(8)
	isZIP := bytes.HasPrefix(header, []byte("PK\x03\x04")) || bytes.HasPrefix(header, []byte("PK\x05\x06"))
	isAudio := len(header) >= 8 && string(header[4:8]) == "ftyp"
	if ext == ".zip" && !isZIP || ext == ".m4b" && !isAudio {
		return publicError("Содержимое файла не соответствует формату аудиокниги.")
	}
	n, err := io.Copy(dst, reader)
	if err != nil {
		return publicError("Не удалось сохранить аудиокнигу. Проверьте подключение и свободное место.")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if resp.ContentLength >= 0 && n != resp.ContentLength {
		return publicError("Файл аудиокниги загружен не полностью.")
	}
	if ext == ".zip" && !validBookZIP(ctx, dst, n) || ext == ".m4b" && !validM4B(ctx, dst, n, resp.ContentLength >= 0) {
		return publicError("Файл аудиокниги повреждён или загружен не полностью.")
	}
	return nil
}
