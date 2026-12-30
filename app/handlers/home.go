package handlers

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/a-h/templ"
	"github.com/enchant97/hasty-paste/app/components"
	"github.com/enchant97/hasty-paste/app/core"
	"github.com/enchant97/hasty-paste/app/middleware"
	"github.com/enchant97/hasty-paste/app/services"
	"github.com/go-chi/chi/v5"
	"github.com/go-playground/validator/v10"
	"github.com/google/uuid"
)

func makeExpiryTime(timeConfig core.ExpiryTimeConfig) time.Time {
	t := time.Now().UTC()
	t = t.Add(time.Hour * time.Duration(timeConfig.Hours))
	t = t.AddDate(
		timeConfig.Years,
		timeConfig.Months,
		timeConfig.Days,
	)
	return t
}

type HomeHandler struct {
	service         services.HomeService
	validator       *validator.Validate
	authProvider    *middleware.AuthenticationProvider
	sessionProvider *middleware.SessionProvider
	appConfig       *core.AppConfig
}

func (h HomeHandler) Setup(
	r *chi.Mux,
	service services.HomeService,
	v *validator.Validate,
	ap *middleware.AuthenticationProvider,
	sp *middleware.SessionProvider,
	appConfig *core.AppConfig,
) {
	h = HomeHandler{
		service:         service,
		validator:       v,
		authProvider:    ap,
		sessionProvider: sp,
		appConfig:       appConfig,
	}
	r.Group(func(r chi.Router) {
		r.Use(ap.ProviderMiddleware)
		r.Use(sp.ProviderMiddleware)
		r.Get("/", h.GetHomePage)
		r.Get("/~/{pasteID}", h.GetPasteIDRedirect)
		r.Get("/new", h.GetNewPastePage)
		r.Post("/new/_post", h.PostNewPastePage)
		r.Post("/manage/paste/{pasteID}/_delete", h.PostDeletePaste)
		r.Post("/manage/user/_delete", h.PostDeleteUser)
	})
}

func (h *HomeHandler) GetHomePage(w http.ResponseWriter, r *http.Request) {
	if latestPastes, err := h.service.GetLatestPublicPastes(); err != nil {
		InternalErrorResponse(w, err)
	} else {
		templ.Handler(components.IndexPage(latestPastes)).ServeHTTP(w, r)
	}
}

func (h *HomeHandler) GetPasteIDRedirect(w http.ResponseWriter, r *http.Request) {
	pasteID, err := uuid.Parse(r.PathValue("pasteID"))
	if err != nil {
		NotFoundErrorResponse(w, r)
		return
	}
	if parts, err := h.service.GetPastePathPartsByPasteID(
		h.authProvider.GetCurrentUserID(r),
		pasteID,
	); err != nil {
		if errors.Is(err, services.ErrNotFound) {
			NotFoundErrorResponse(w, r)
		} else {
			InternalErrorResponse(w, err)
		}
	} else {
		p, err := url.JoinPath("/@/", parts.Username, parts.Slug)
		if err != nil {
			InternalErrorResponse(w, err)
		} else {
			http.Redirect(w, r, p, http.StatusTemporaryRedirect)
		}
	}
}

func (h *HomeHandler) GetNewPastePage(w http.ResponseWriter, r *http.Request) {
	if !h.appConfig.AnonymousPastesEnabled && h.authProvider.IsCurrentUserAnonymous(r) {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}

	w.Header().Set("Cache-Control", "no-store")
	csrfToken := GenerateCSRFToken(w, h.appConfig.SecureMode())

	var defaultExpiry *time.Time
	if h.authProvider.IsCurrentUserAnonymous(r) && h.appConfig.Expiry.Anonymous.Enabled {
		t := makeExpiryTime(h.appConfig.Expiry.Anonymous)
		defaultExpiry = &t

	} else if !h.authProvider.IsCurrentUserAnonymous(r) && h.appConfig.Expiry.Users.Enabled {
		t := makeExpiryTime(h.appConfig.Expiry.Users)
		defaultExpiry = &t
	}
	templ.Handler(components.NewPastePage(
		h.appConfig.AttachmentsEnabled,
		defaultExpiry,
		csrfToken,
	)).ServeHTTP(w, r)
}

func (h *HomeHandler) PostNewPastePage(w http.ResponseWriter, r *http.Request) {
	// ensure current user can create new pastes
	if !h.appConfig.AnonymousPastesEnabled && h.authProvider.IsCurrentUserAnonymous(r) {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	// impose max body size limit
	r.Body = http.MaxBytesReader(w, r.Body, h.appConfig.MaxPasteSize)
	// parse the form
	if err := r.ParseMultipartForm(1048576); err != nil {
		if _, ok := err.(*http.MaxBytesError); ok {
			http.Error(w, "Content Too Large", http.StatusRequestEntityTooLarge)
		} else {
			http.Error(w, "Bad Request", http.StatusBadRequest)
		}
		return
	}

	csrfToken := r.PostFormValue("csrfToken")
	if ConsumeCSRFToken(w, r, csrfToken, h.appConfig.SecureMode()) != nil {
		http.Error(w, "Bad Request", http.StatusBadRequest)
		return
	}

	// Process all given attachments (if enabled)
	var attachments []core.NewPasteFormAttachment
	if h.appConfig.AttachmentsEnabled {
		attachments = make([]core.NewPasteFormAttachment, len(r.MultipartForm.File["pasteAttachmentFile[]"]))
		for i, fileHeader := range r.MultipartForm.File["pasteAttachmentFile[]"] {
			attachment := core.NewPasteFormAttachment{
				Slug: strings.Trim(fileHeader.Filename, " "),
				Size: fileHeader.Size,
				Type: fileHeader.Header.Get("Content-Type"),
				Open: fileHeader.Open,
			}
			attachments[i] = attachment
		}
	}

	pasteSlug := r.PostFormValue("pasteSlug")
	if pasteSlug == "" {
		pasteSlug = core.GenerateRandomSlug(h.appConfig.RandomSlugLength)
	}

	visibility := r.PostFormValue("pasteVisibility")
	if h.authProvider.IsCurrentUserAnonymous(r) {
		visibility = "public"
	}

	var expiry *time.Time

	if v := r.PostFormValue("pasteExpiry"); v != "" {
		if t, err := time.Parse("2006-01-02T15:04", v); err != nil {
			http.Error(w, "Bad Request", http.StatusBadRequest)
			return
		} else {
			expiry = &t
		}
	}

	// set an expiry if provided is to long or unset when expiry limit is enabled
	if h.authProvider.IsCurrentUserAnonymous(r) &&
		h.appConfig.Expiry.Anonymous.LimitEnabled &&
		(expiry == nil || expiry.After(makeExpiryTime(h.appConfig.Expiry.Anonymous))) {
		t := makeExpiryTime(h.appConfig.Expiry.Anonymous)
		expiry = &t
	} else if !h.authProvider.IsCurrentUserAnonymous(r) &&
		h.appConfig.Expiry.Users.LimitEnabled &&
		(expiry == nil || expiry.After(makeExpiryTime(h.appConfig.Expiry.Users))) {
		t := makeExpiryTime(h.appConfig.Expiry.Users)
		expiry = &t
	}

	form := core.NewPasteForm{
		Slug:          strings.Trim(pasteSlug, " "),
		Content:       r.PostFormValue("pasteContent"),
		ContentFormat: r.PostFormValue("pasteContentFormat"),
		Visibility:    visibility,
		Expiry:        expiry,
		Attachments:   attachments,
	}

	if err := h.validator.Struct(form); err != nil {
		http.Error(w, "Bad Request", http.StatusBadRequest)
		return
	}

	if pasteID, err := h.service.NewPaste(h.authProvider.GetCurrentUserID(r), form); err != nil {
		if errors.Is(err, services.ErrConflict) {
			s := h.sessionProvider.GetSession(r)
			s.AddFlash(middleware.CreateErrorFlash("paste with that slug already exists"))
			s.Save(r, w) // TODO handle error
			http.Redirect(w, r, "/new", http.StatusFound)
		} else {
			InternalErrorResponse(w, err)
		}
		return
	} else {
		http.Redirect(w, r, fmt.Sprintf("/~/%s", pasteID.String()), http.StatusSeeOther)
	}
}

func (h *HomeHandler) PostDeletePaste(w http.ResponseWriter, r *http.Request) {
	if h.authProvider.IsCurrentUserAnonymous(r) {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}

	csrfToken := r.PostFormValue("csrfToken")
	if ConsumeCSRFToken(w, r, csrfToken, h.appConfig.SecureMode()) != nil {
		http.Error(w, "Bad Request", http.StatusBadRequest)
		return
	}

	pasteID, err := uuid.Parse(r.PathValue("pasteID"))
	if err != nil {
		NotFoundErrorResponse(w, r)
		return
	}
	if err := h.service.DeletePasteByID(h.authProvider.GetCurrentUserID(r), pasteID); err != nil {
		InternalErrorResponse(w, err)
	} else {
		http.Redirect(w, r, fmt.Sprintf("/@/%s", h.authProvider.GetCurrentUsername(r)), http.StatusSeeOther)
	}
}

func (h *HomeHandler) PostDeleteUser(w http.ResponseWriter, r *http.Request) {
	if h.authProvider.IsCurrentUserAnonymous(r) {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}

	csrfToken := r.PostFormValue("csrfToken")
	if ConsumeCSRFToken(w, r, csrfToken, h.appConfig.SecureMode()) != nil {
		http.Error(w, "Bad Request", http.StatusBadRequest)
		return
	}

	if err := h.service.DeleteUserByID(h.authProvider.GetCurrentUserID(r)); err != nil {
		InternalErrorResponse(w, err)
	} else {
		h.authProvider.ClearCookieAuthToken(w)
		http.Redirect(w, r, "/", http.StatusSeeOther)
	}
}
