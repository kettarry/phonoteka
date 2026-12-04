package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/kettarry/phonoteka/internal/appservice"
	"github.com/kettarry/phonoteka/internal/model"
	"github.com/kettarry/phonoteka/internal/search"
	"github.com/kettarry/phonoteka/internal/store"
)

func TestNativeOfflineSearchRetainsIndexedRecording(t *testing.T) {
	dir := t.TempDir()
	p, err := store.OpenPreferences(dir)
	if err != nil {
		t.Fatal(err)
	}
	index, err := store.OpenIndex(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer index.Close()
	online := true
	rutor := fixtureSource{id: "rutor"}
	service := appservice.New(p, search.New(index), func(context.Context, string) (model.Adapter, error) {
		if !online {
			return nil, errors.New("private upstream failure")
		}
		return &rutor, nil
	}, nil)
	seeded, err := service.Find(t.Context(), "rutor", "Детство", nil, "all")
	if err != nil || len(seeded.Items) != 1 {
		t.Fatal(seeded, err)
	}
	online = false
	input, send := io.Pipe()
	receive, output := io.Pipe()
	stopped := make(chan error, 1)
	go func() { stopped <- serve(input, output, service, false, ""); output.Close() }()
	defer func() {
		send.Close()
		io.Copy(io.Discard, receive)
		if err := <-stopped; err != nil {
			t.Error(err)
		}
		receive.Close()
	}()
	read := json.NewDecoder(receive)
	var ready event
	if err := read.Decode(&ready); err != nil || ready.Type != "ready" {
		t.Fatal(ready, err)
	}
	req := request{V: 1, ID: "offline", Op: "search", Source: "rutor", Mode: "all", Readers: []string{"Анна Петрова", "Иван Иванов"}}
	if err := json.NewEncoder(send).Encode(req); err != nil {
		t.Fatal(err)
	}
	var result event
	if err := read.Decode(&result); err != nil || result.Failed == nil || !*result.Failed || result.Items == nil || len(*result.Items) != 1 || result.Notes == nil || len(*result.Notes) == 0 {
		t.Fatal(result, err)
	}
	row := (*result.Items)[0]
	if row.Origin != "index" || row.Page != seeded.Items[0].PageURL || row.Observed == nil || *row.Observed != *seeded.Items[0].Observed || !slices.Equal(row.Matched, []string{"Анна Петрова", "Иван Иванов"}) || !strings.HasSuffix(row.Filename, ".torrent") {
		t.Fatal(row)
	}
	var done event
	if err := read.Decode(&done); err != nil || done.Type != "done" {
		t.Fatal(done, err)
	}
}
