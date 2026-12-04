package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os/exec"

	"gitlab.com/kettary/media-search/internal/appservice"
)

func (h *Handler) browser(w http.ResponseWriter, r *http.Request, raw []byte) {
	var req struct{ Action, Source, ID, Page string }
	var page string
	if json.Unmarshal(raw, &req) == nil {
		page = appservice.PageURL(req.Action, req.Source, req.ID, req.Page)
	}
	if page == "" {
		problem(w, 400, "Проверьте источник и раздачу.")
		return
	}
	browser, err := h.openBrowser(r.Context(), page)
	if err != nil {
		problem(w, 503, "Не удалось открыть браузер на Mac.")
		return
	}
	reply(w, 200, map[string]string{"browser": browser})
}

func openBrowser(ctx context.Context, page string) (string, error) {
	for _, app := range []struct{ bundle, name string }{
		{"com.google.Chrome", "в Google Chrome"},
		{"org.chromium.Chromium", "в Chromium"},
		{"com.brave.Browser", "в Brave"},
		{"com.microsoft.edgemac", "в Microsoft Edge"},
	} {
		if exec.CommandContext(ctx, "/usr/bin/open", "-b", app.bundle, page).Run() == nil {
			return app.name, nil
		}
	}
	if exec.CommandContext(ctx, "/usr/bin/open", page).Run() == nil {
		return "в браузере по умолчанию", nil
	}
	return "", errors.New("browser unavailable")
}
