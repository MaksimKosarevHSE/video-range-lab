package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
)

var contentRange = regexp.MustCompile("^bytes ([0-9]+)-([0-9]+)/([0-9]+)$")

type downloadOptions struct {
	url       string
	output    string
	sha256    string
	stopAfter int64
}

func download(ctx context.Context, client *http.Client, options downloadOptions) error {
	address, err := url.Parse(options.url)
	if err != nil || address.Hostname() == "" || address.User != nil ||
		(address.Scheme != "http" && address.Scheme != "https") {
		return errors.New("укажи прямой URL с http или https без учётных данных")
	}
	expected, err := hex.DecodeString(options.sha256)
	if err != nil || len(expected) != sha256.Size {
		return errors.New("SHA-256 должен состоять из 64 шестнадцатеричных символов")
	}
	if options.output == "" || options.stopAfter < 0 {
		return errors.New("нужен путь к файлу и неотрицательный предел загрузки")
	}
	options.sha256 = hex.EncodeToString(expected)
	if err := os.MkdirAll(filepath.Dir(options.output), 0755); err != nil {
		return err
	}
	lock, err := os.OpenFile(options.output+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("не удалось заблокировать путь %s для загрузки: %w", options.output, err)
	}

	_, err = os.Lstat(options.output)
	if err == nil {
		sum, err := hashFile(options.output)
		if err != nil {
			return err
		}
		if sum != options.sha256 {
			return fmt.Errorf("файл %s уже существует с другим SHA-256, выбери другой путь", options.output)
		}
		fmt.Printf("Файл уже готов. SHA-256 %s\n", sum)
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	partPath := options.output + ".part"
	statePath := partPath + ".json"
	part, err := os.OpenFile(partPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer part.Close()
	info, err := part.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s должен быть обычным файлом", partPath)
	}
	saved, err := loadState(statePath)
	if err != nil {
		return err
	}
	offset := info.Size()
	if saved.URL != options.url || offset > saved.Size {
		offset = 0
	}
	if offset > 0 && offset == saved.Size {
		sum, err := hashFile(partPath)
		if err != nil {
			return err
		}
		if sum == options.sha256 {
			return publish(partPath, options.output, sum)
		}
		offset = 0
	}
	if !strongETag(saved.ETag) {
		offset = 0
	}
	if options.stopAfter > 0 && offset >= options.stopAfter {
		printPause(offset, saved.Size)
		return nil
	}

	resp, err := get(ctx, client, options.url, offset, saved.ETag)
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable && offset > 0 {
		resp.Body.Close()
		fmt.Println("Диапазон отклонён. Запрашиваем файл целиком.")
		offset = 0
		resp, err = get(ctx, client, options.url, 0, "")
		if err != nil {
			return err
		}
	}
	defer resp.Body.Close()

	total, err := transferSize(resp, offset, saved)
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusOK {
		if offset > 0 {
			fmt.Println("Сервер прислал полный файл. Начинаем с нуля.")
		}
		offset = 0
		if err := part.Truncate(0); err != nil {
			return err
		}
		if err := part.Sync(); err != nil {
			return err
		}
		state := partialState{URL: options.url, ETag: resp.Header.Get("ETag"), Size: total}
		if err := saveState(statePath, state); err != nil {
			return err
		}
	}
	if _, err := part.Seek(offset, io.SeekStart); err != nil {
		return err
	}
	limit := total
	if options.stopAfter > 0 {
		limit = min(total, options.stopAfter)
	}

	copied, err := io.CopyN(part, resp.Body, limit-offset)
	stored := offset + copied
	fmt.Printf("Принято за эту попытку %d байт, сохранено %d из %d\n", copied, stored, total)
	if err := errors.Join(err, part.Sync()); err != nil {
		return fmt.Errorf("загрузка остановилась на %d байтах: %w", stored, err)
	}
	if stored < total {
		printPause(stored, total)
		return nil
	}
	sum, err := hashFile(partPath)
	if err != nil {
		return err
	}
	if sum != options.sha256 {
		return fmt.Errorf("SHA-256 не совпал, получен %s. Данные сохранены в %s", sum, partPath)
	}
	return publish(partPath, options.output, sum)
}

func get(ctx context.Context, client *http.Client, address string, offset int64, etag string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept-Encoding", "identity")
	if offset > 0 {
		header := fmt.Sprintf("bytes=%d-", offset)
		request.Header.Set("Range", header)
		request.Header.Set("If-Range", etag)
		fmt.Printf("Range: %s\nIf-Range: %s\n", header, etag)
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	fmt.Printf("%s %s\n", response.Proto, response.Status)
	for _, name := range []string{"Content-Range", "ETag"} {
		if value := response.Header.Get(name); value != "" {
			fmt.Printf("%s: %s\n", name, value)
		}
	}
	return response, nil
}

func transferSize(resp *http.Response, offset int64, saved partialState) (int64, error) {
	if encoding := resp.Header.Get("Content-Encoding"); encoding != "" && !strings.EqualFold(encoding, "identity") {
		return 0, fmt.Errorf("неподдерживаемое Content-Encoding %q", encoding)
	}
	switch resp.StatusCode {
	case http.StatusOK:
		if resp.ContentLength < 0 {
			return 0, errors.New("полный ответ должен содержать Content-Length")
		}
		return resp.ContentLength, nil
	case http.StatusPartialContent:
		if offset == 0 {
			return 0, errors.New("сервер прислал 206 без запроса Range")
		}
		raw := resp.Header.Get("Content-Range")
		match := contentRange.FindStringSubmatch(raw)
		if match == nil {
			return 0, fmt.Errorf("некорректный Content-Range %q", raw)
		}
		start, startErr := strconv.ParseInt(match[1], 10, 64)
		end, endErr := strconv.ParseInt(match[2], 10, 64)
		total, totalErr := strconv.ParseInt(match[3], 10, 64)
		if startErr != nil || endErr != nil || totalErr != nil ||
			start != offset || total != saved.Size || end != total-1 || end < start {
			return 0, fmt.Errorf("Content-Range %q не совпадает с сохранённым файлом", raw)
		}
		if etag := resp.Header.Get("ETag"); etag != "" && etag != saved.ETag {
			return 0, errors.New("ETag изменился в ответе 206")
		}
		if resp.ContentLength != total-offset {
			return 0, errors.New("Content-Length не совпадает с длиной запрошенного диапазона")
		}
		return total, nil
	default:
		return 0, fmt.Errorf("загрузка недоступна, сервер ответил %s", resp.Status)
	}
}

func strongETag(etag string) bool {
	return len(etag) >= 2 && etag[0] == '"' && etag[len(etag)-1] == '"' &&
		!strings.ContainsAny(etag[1:len(etag)-1], "\"\r\n")
}

func printPause(stored, total int64) {
	fmt.Printf("Пауза на %d из %d байт. Для продолжения запусти команду без -stop-after.\n", stored, total)
}
