package app

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"strconv"

	"github.com/factorialhq/factor/storage"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

/*
Files are the org's uploads, kept in App.Store (pkg/storage: local disk or S3, config.Config.Storage) with no table:
an upload gets a new id, and its object key starts with the request's org (fileKey), so a request only ever names its
own org's files and another org's id is not found. Uploading needs FilesWrite and downloading FilesRead, held by the
role of the user's membership in the request's org while active (Session.Can), as notes need NotesRead. The routes
answer JSON errors, as a script or a page's fetch sends them.

Without a table, files are only found by the id their upload answered with: nothing lists an org's files or deletes
one, erasing an org leaves its files in the store, and an upload's original filename isn't kept (a download is named
by its id). FILE_MAX_BYTES caps each file, but nothing caps an org's total, which on the default local disk is the
server's own disk. A files table with each one's org, name and size is where listing, deleting and a quota would go.
*/

const (
	// R_FILES uploads a file: a multipart/form-data post, its file in the field "file"
	R_FILES = "/files"
	// R_FILE downloads one, by the id its upload answered with
	R_FILE = "/files/{id}"

	// FILE_MAX_BYTES caps an upload's request body
	FILE_MAX_BYTES = 10 << 20
	// FILE_FORM_MEMORY_BYTES of an upload are held in memory while it's stored, the rest in a temporary file
	FILE_FORM_MEMORY_BYTES = 1 << 20
	// FILE_CONTENT_TYPE is a file's content type when its upload named none, or one that doesn't parse
	FILE_CONTENT_TYPE = "application/octet-stream"
)

// UploadedFile is what an upload answers with: the file's id, and the path that downloads it
type UploadedFile struct {
	Id          uuid.UUID `json:"id"`
	Url         string    `json:"url"`
	SizeBytes   int64     `json:"size_bytes"`
	ContentType string    `json:"content_type"`
}

// fileKey is the object key of org's file id
func fileKey(org uuid.UUID, id uuid.UUID) string {
	return "orgs/" + org.String() + "/files/" + id.String()
}

// fileUrl is the path that downloads file id
func fileUrl(id uuid.UUID) string {
	return R_FILES + "/" + id.String()
}

func (a *App) mountFiles(r chi.Router) {
	r.Post(R_FILES, a.uploadFile)
	r.Get(R_FILE, a.downloadFile)
}

/*
fileScope is the request's scope when it's signed in (resolveScope) as a member of an org whose role holds permission,
or answers it and returns false. The permission is read in a short transaction of its own that ends before the file is
stored or sent, so a slow client holds no connection.
*/
func (a *App) fileScope(w http.ResponseWriter, r *http.Request, permission Permission) (OrgScope, bool) {
	scope := ScopeFrom(r.Context())
	if scope.User.Id == uuid.Nil {
		a.refusals.ApiInvalidCredentials(w, r)
		return scope, false
	}
	if scope.OrgId == uuid.Nil {
		a.writeError(w, r, true, http.StatusForbidden, "Files belong to an org, and you aren't a member of one")
		return scope, false
	}
	can, err := Tx(r.Context(), a.Pool, false, func(s Session) (bool, error) {
		return s.Can(permission)
	})
	if err != nil {
		log.Printf("checking a files permission: %v", err)
		a.writeError(w, r, true, http.StatusInternalServerError, "Something went wrong, please try again")
		return scope, false
	}
	if !can {
		a.refusals.ApiInvalidPermissions(w, r, string(permission))
		return scope, false
	}
	return scope, true
}

/*
uploadFile stores the posted file as a new one of the org's, and answers 201 with its UploadedFile. The post must come
from BaseUrl's origin, so another site can't upload with a browser's cookie, and fit in FILE_MAX_BYTES.
*/
func (a *App) uploadFile(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Header.Get("Origin") != a.Cfg.BaseUrl {
		a.writeError(w, r, true, http.StatusForbidden, "Uploads must come from the app's own pages")
		return
	}
	scope, ok := a.fileScope(w, r, FilesWrite)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, FILE_MAX_BYTES)
	// before parsing, which can fail with the form's temporary files already written: on a malformed query string
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()
	if err := r.ParseMultipartForm(FILE_FORM_MEMORY_BYTES); err != nil {
		if tooBig := (*http.MaxBytesError)(nil); errors.As(err, &tooBig) {
			a.writeError(w, r, true, http.StatusRequestEntityTooLarge, "Files can be at most "+strconv.Itoa(FILE_MAX_BYTES>>20)+" MB")
			return
		}
		a.writeError(w, r, true, http.StatusBadRequest, "Send the file as multipart/form-data, in a field named file")
		return
	}
	file, header, err := r.FormFile("file")
	if err != nil {
		a.writeError(w, r, true, http.StatusBadRequest, "Send the file as multipart/form-data, in a field named file")
		return
	}
	defer file.Close()

	uploaded := UploadedFile{Id: uuid.Must(uuid.NewV7()), SizeBytes: header.Size, ContentType: FILE_CONTENT_TYPE}
	uploaded.Url = fileUrl(uploaded.Id)
	if mediaType, params, err := mime.ParseMediaType(header.Header.Get("Content-Type")); err == nil {
		if formatted := mime.FormatMediaType(mediaType, params); formatted != "" {
			uploaded.ContentType = formatted
		}
	}
	err = a.Store.Put(r.Context(), storage.PutInput{
		Key: fileKey(scope.OrgId, uploaded.Id), Body: file, SizeBytes: header.Size, ContentType: uploaded.ContentType,
	})
	if err != nil {
		log.Printf("storing an upload: %v", err)
		a.writeError(w, r, true, http.StatusInternalServerError, "Something went wrong, please try again")
		return
	}
	body, err := json.Marshal(uploaded)
	if err != nil {
		log.Printf("answering an upload: %v", err)
		a.writeError(w, r, true, http.StatusInternalServerError, "Something went wrong, please try again")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Location", uploaded.Url)
	w.WriteHeader(http.StatusCreated)
	_, _ = w.Write(body)
}

/*
downloadFile sends the org's file named in the path, 404 when the org has none by that id. Always as an attachment that
browsers mustn't sniff or run, whatever content type its upload claimed: an HTML or SVG file shown on the app's origin
could run script as whoever opens it.
*/
func (a *App) downloadFile(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	scope, ok := a.fileScope(w, r, FilesRead)
	if !ok {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		a.writeError(w, r, true, http.StatusNotFound, "File not found")
		return
	}
	object, err := a.Store.Get(r.Context(), fileKey(scope.OrgId, id))
	if errors.Is(err, storage.ErrNotFound) {
		a.writeError(w, r, true, http.StatusNotFound, "File not found")
		return
	}
	if err != nil {
		log.Printf("reading file %s: %v", id, err)
		a.writeError(w, r, true, http.StatusInternalServerError, "Something went wrong, please try again")
		return
	}
	defer object.Body.Close()
	h := w.Header()
	h.Set("Content-Type", FILE_CONTENT_TYPE)
	if object.ContentType != "" {
		h.Set("Content-Type", object.ContentType)
	}
	h.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": id.String()}))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox")
	if object.SizeBytes > 0 {
		h.Set("Content-Length", strconv.FormatInt(object.SizeBytes, 10))
	}
	if object.ETag != "" {
		h.Set("ETag", object.ETag)
	}
	if !object.LastModified.IsZero() {
		h.Set("Last-Modified", object.LastModified.Format(http.TimeFormat))
	}
	if _, err := io.Copy(w, object.Body); err != nil {
		log.Printf("sending file %s: %v", id, err)
	}
}
