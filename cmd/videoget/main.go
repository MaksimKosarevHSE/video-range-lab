package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	var options downloadOptions
	flag.StringVar(&options.url, "url", "", "прямой URL видео")
	flag.StringVar(&options.output, "out", "video.mp4", "путь к итоговому файлу")
	flag.StringVar(&options.sha256, "sha256", "", "ожидаемый SHA-256 от сервера")
	flag.Int64Var(&options.stopAfter, "stop-after", 0, "остановка на указанном суммарном числе байт")
	flag.Parse()
	if flag.NArg() != 0 || options.url == "" || options.sha256 == "" {
		flag.Usage()
		os.Exit(2)
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	transport := http.DefaultTransport.(*http.Transport).Clone()
	defer transport.CloseIdleConnections()
	transport.ResponseHeaderTimeout = 20 * time.Second
	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	if err := download(ctx, client, options); err != nil {
		if ctx.Err() != nil {
			fmt.Fprintln(os.Stderr, "Загрузка прервана. Повторный запуск продолжит её при действительном ETag.")
			os.Exit(130)
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
