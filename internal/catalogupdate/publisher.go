// Package catalogupdate updates the publicly distributed offline audiobook catalog.
package catalogupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	resourceAPI           = "https://cloud-api.yandex.net/v1/disk/public/resources"
	publicFolder          = "https://disk.yandex.ru/d/EPd4aUMWzv2aSQ"
	maxArchiveBytes int64 = 1 << 30
)

// Release describes an archive in the public folder. URL is temporary and should not be logged.
type Release struct {
	Name   string
	SHA256 string
	Size   int64
	URL    string
}

type Publisher struct{ client *http.Client }

func NewPublisher() *Publisher {
	return &Publisher{client: &http.Client{Timeout: 30 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 || !storageURL(via[0].URL) || !storageURL(req.URL) {
			return http.ErrUseLastResponse
		}
		// Avoid disclosing the first CDN's signed query in the next CDN's Referer.
		req.Header.Del("Referer")
		return nil
	}}}
}

func storageURL(u *url.URL) bool {
	if u == nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" {
		return false
	}
	switch strings.ToLower(u.Host) {
	case "downloader.disk.yandex.ru", "mds.storage.yandex.net":
		return true
	}
	return false
}

func validReleaseName(name string) bool {
	date, ok := strings.CutPrefix(name, "csv_")
	if !ok {
		return false
	}
	date, ok = strings.CutSuffix(date, ".7z")
	if !ok {
		return false
	}
	_, err := time.Parse("20060102", date)
	return err == nil
}

func (r Release) validate() error {
	u, err := url.Parse(r.URL)
	digest, hexErr := hex.DecodeString(r.SHA256)
	if !validReleaseName(r.Name) || r.Size <= 0 || r.Size > maxArchiveBytes || hexErr != nil || len(digest) != sha256.Size || err != nil || !storageURL(u) {
		return errors.New("неполные или некорректные данные о выпуске каталога")
	}
	return nil
}

func (p *Publisher) get(ctx context.Context, address string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, errors.New("неверный адрес ресурса каталога")
	}
	res, err := p.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("соединение с хранилищем каталога прервано")
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("хранилище каталога вернуло HTTP %d", res.StatusCode)
	}
	return res, nil
}

type folderPage struct {
	Offset int `json:"offset"`
	Total  int `json:"total"`
	Items  []struct {
		Type   string `json:"type"`
		Name   string `json:"name"`
		Size   int64  `json:"size"`
		SHA256 string `json:"sha256"`
		File   string `json:"file"`
	} `json:"items"`
}

func (p *Publisher) folder(ctx context.Context, offset int) (*folderPage, error) {
	params := url.Values{"public_key": {publicFolder}, "limit": {"100"}, "offset": {strconv.Itoa(offset)}}
	res, err := p.get(ctx, resourceAPI+"?"+params.Encode())
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	const maxPage = 2 << 20
	data, err := io.ReadAll(io.LimitReader(res.Body, maxPage+1))
	if err != nil || len(data) > maxPage {
		return nil, errors.New("не удалось прочитать список выпусков каталога")
	}
	var listing struct {
		Page *folderPage `json:"_embedded"`
	}
	if json.Unmarshal(data, &listing) != nil || listing.Page == nil || listing.Page.Offset != offset || listing.Page.Total < offset+len(listing.Page.Items) {
		return nil, errors.New("неверный формат списка выпусков каталога")
	}
	return listing.Page, nil
}

// Latest finds the most recent dated CSV archive, independently of the folder's ordering.
func (p *Publisher) Latest(ctx context.Context) (Release, error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	var latest Release
	for offset := 0; ; {
		page, err := p.folder(ctx, offset)
		if err != nil {
			return Release{}, err
		}
		for _, entry := range page.Items {
			if entry.Type == "file" && validReleaseName(entry.Name) && entry.Name > latest.Name {
				latest = Release{Name: entry.Name, SHA256: strings.ToLower(entry.SHA256), Size: entry.Size, URL: entry.File}
			}
		}
		offset += len(page.Items)
		if offset == page.Total {
			break
		}
		if len(page.Items) == 0 {
			return Release{}, errors.New("неполный список выпусков каталога")
		}
	}
	if latest.Name == "" {
		return Release{}, errors.New("в публичной папке нет снимка каталога")
	}
	if err := latest.validate(); err != nil {
		return Release{}, err
	}
	return latest, nil
}

// Download streams the archive into w. The caller must discard it on any error.
func (p *Publisher) Download(ctx context.Context, r Release, w io.Writer) error {
	if err := r.validate(); err != nil {
		return err
	}
	res, err := p.get(ctx, r.URL)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.ContentLength >= 0 && res.ContentLength != r.Size {
		return errors.New("размер архива отличается от опубликованного")
	}
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(w, hash), io.LimitReader(res.Body, r.Size+1))
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.New("не удалось записать архив каталога")
	}
	if n != r.Size || !strings.EqualFold(hex.EncodeToString(hash.Sum(nil)), r.SHA256) {
		return errors.New("размер или SHA-256 архива отличается от опубликованного")
	}
	return nil
}
