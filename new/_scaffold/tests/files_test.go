package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"path/filepath"
	"testing"

	"github.com/factorialhq/factor/auth"
	"github.com/factorialhq/factor/mail"
	"scaffold/internal/app"
	"scaffold/internal/migrations"

	"github.com/google/uuid"
)

// upload posts body to R_FILES as b, a multipart file of contentType, from origin
func upload(b *browser, origin string, contentType string, body []byte) *httptest.ResponseRecorder {
	b.t.Helper()
	return uploadTo(b, app.R_FILES, origin, contentType, body)
}

// uploadTo is upload to path, R_FILES with a query string, say
func uploadTo(b *browser, path string, origin string, contentType string, body []byte) *httptest.ResponseRecorder {
	b.t.Helper()
	var form bytes.Buffer
	writer := multipart.NewWriter(&form)
	header := textproto.MIMEHeader{}
	header.Set("Content-Disposition", `form-data; name="file"; filename="upload.bin"`)
	header.Set("Content-Type", contentType)
	part, err := writer.CreatePart(header)
	if err != nil {
		b.t.Fatal(err)
	}
	if _, err := part.Write(body); err != nil {
		b.t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		b.t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, BASE_URL+path, &form)
	r.Header.Set("Content-Type", writer.FormDataContentType())
	r.Header.Set("Origin", origin)
	return b.send(r)
}

// an org's member uploads a file and downloads it back; it's kept under the org's prefix, so another org's member, a
// signed-in user in no org, and a signed-out browser can't read it
func TestFiles(t *testing.T) {
	t.Parallel()
	cfg, pool := newDatabase(t)
	store := newStore(t)
	handler := newRouter(t, cfg, pool, &mail.Fake{}, store)
	orgA := newOrg(t, pool, "Org A", "member", app.FilesRead, app.FilesWrite)
	orgB := newOrg(t, pool, "Org B", "member", app.FilesRead, app.FilesWrite)
	orgA.addMember(t, pool, user(t, pool, USER_EMAIL))
	orgB.addMember(t, pool, user(t, pool, "bob@example.com"))
	user(t, pool, "nobody@example.com")
	ada := signIn(t, handler, pool, USER_EMAIL, orgA.id)
	bob := signIn(t, handler, pool, "bob@example.com", orgB.id)
	nobody := signIn(t, handler, pool, "nobody@example.com", uuid.Nil)
	signedOut := newBrowser(t, handler)

	body := []byte("<svg onload=alert(1)>")
	w := upload(ada, BASE_URL, "image/svg+xml", body)
	if w.Code != http.StatusCreated {
		t.Fatalf("upload: %d %s", w.Code, w.Body.String())
	}
	var uploaded app.UploadedFile
	if err := json.Unmarshal(w.Body.Bytes(), &uploaded); err != nil {
		t.Fatal(err)
	}
	if uploaded.Url != app.R_FILES+"/"+uploaded.Id.String() || w.Header().Get("Location") != uploaded.Url ||
		uploaded.SizeBytes != int64(len(body)) || uploaded.ContentType != "image/svg+xml" {
		t.Fatalf("unexpected upload answer %+v, location %q", uploaded, w.Header().Get("Location"))
	}
	object, err := store.Get(context.Background(), "orgs/"+orgA.id.String()+"/files/"+uploaded.Id.String())
	if err != nil {
		t.Fatalf("the file isn't under its org's prefix: %v", err)
	}
	object.Body.Close()

	w = ada.do(http.MethodGet, uploaded.Url, nil)
	if w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), body) {
		t.Fatalf("download: %d %q", w.Code, w.Body.String())
	}
	// served as an attachment browsers won't sniff or run, whatever the upload's content type
	h := w.Header()
	if h.Get("Content-Type") != "image/svg+xml" || h.Get("X-Content-Type-Options") != "nosniff" ||
		h.Get("Content-Disposition") != `attachment; filename=`+uploaded.Id.String() || h.Get("Content-Security-Policy") != "sandbox" ||
		h.Get("ETag") == "" || h.Get("Last-Modified") == "" {
		t.Fatalf("unexpected download headers %v", h)
	}

	expect(t, bob.do(http.MethodGet, uploaded.Url, nil), http.StatusNotFound, "", "File not found")
	expect(t, nobody.do(http.MethodGet, uploaded.Url, nil), http.StatusForbidden, "", "aren't a member")
	expect(t, signedOut.do(http.MethodGet, uploaded.Url, nil), http.StatusUnauthorized, "", "invalid credentials")
	expect(t, ada.do(http.MethodGet, app.R_FILES+"/"+uuid.NewString(), nil), http.StatusNotFound, "", "File not found")
	expect(t, ada.do(http.MethodGet, app.R_FILES+"/not-an-id", nil), http.StatusNotFound, "", "File not found")

	// bob's upload of the same bytes is his org's own file
	w = upload(bob, BASE_URL, "text/plain", []byte("bob's"))
	var bobs app.UploadedFile
	if err := json.Unmarshal(w.Body.Bytes(), &bobs); err != nil || w.Code != http.StatusCreated {
		t.Fatalf("bob's upload: %d %s", w.Code, w.Body.String())
	}
	expect(t, bob.do(http.MethodGet, bobs.Url, nil), http.StatusOK, "", "bob's")
	expect(t, ada.do(http.MethodGet, bobs.Url, nil), http.StatusNotFound, "", "File not found")
}

// uploading needs FilesWrite and downloading FilesRead, from the role of the user's membership while it's active
func TestFilePermissions(t *testing.T) {
	t.Parallel()
	handler, pool := newOrgApp(t)
	org := newOrg(t, pool, "Org", "writer", app.FilesRead, app.FilesWrite)
	org.addMember(t, pool, user(t, pool, USER_EMAIL))
	ada := signIn(t, handler, pool, USER_EMAIL, org.id)
	w := upload(ada, BASE_URL, "text/plain", []byte("ada's"))
	var uploaded app.UploadedFile
	if err := json.Unmarshal(w.Body.Bytes(), &uploaded); err != nil || w.Code != http.StatusCreated {
		t.Fatalf("upload: %d %s", w.Code, w.Body.String())
	}

	reader := in(t, pool, org.scope, func(s app.Session) (uuid.UUID, error) {
		roles, err := auth.PostgresAccess{}.RolesCreate(s, []auth.RoleCreate{{Name: "reader"}})
		if err != nil {
			return uuid.Nil, err
		}
		_, err = auth.PostgresAccess{}.RolesLinkPermissions(s, []uuid.UUID{roles[0].Id}, []string{string(app.FilesRead)}, true)
		return roles[0].Id, err
	})
	nobody := in(t, pool, org.scope, func(s app.Session) (uuid.UUID, error) {
		roles, err := auth.PostgresAccess{}.RolesCreate(s, []auth.RoleCreate{{Name: "nobody"}})
		if err != nil {
			return uuid.Nil, err
		}
		return roles[0].Id, nil
	})
	in(t, pool, org.scope, exec("insert into memberships(user_id, role_id) values ($1, $2)", user(t, pool, "bob@example.com"), reader))
	in(t, pool, org.scope, exec("insert into memberships(user_id, role_id) values ($1, $2)", user(t, pool, "carol@example.com"), nobody))
	bob := signIn(t, handler, pool, "bob@example.com", org.id)
	carol := signIn(t, handler, pool, "carol@example.com", org.id)

	expect(t, bob.do(http.MethodGet, uploaded.Url, nil), http.StatusOK, "", "ada's")
	expect(t, upload(bob, BASE_URL, "text/plain", []byte("x")), http.StatusForbidden, "", "Missing required permission: 'files.write'")
	expect(t, carol.do(http.MethodGet, uploaded.Url, nil), http.StatusForbidden, "", "Missing required permission: 'files.read'")
	expect(t, upload(carol, BASE_URL, "text/plain", []byte("x")), http.StatusForbidden, "", "Missing required permission: 'files.write'")

	// an inactive role holds nothing
	in(t, pool, org.scope, exec("update roles set active = false where id = $1", org.roleId))
	expect(t, ada.do(http.MethodGet, uploaded.Url, nil), http.StatusForbidden, "", "Missing required permission: 'files.read'")
	expect(t, upload(ada, BASE_URL, "text/plain", []byte("x")), http.StatusForbidden, "", "Missing required permission: 'files.write'")
}

// an org made before a permission was added gets it at the next start, for its owner only
func TestSyncOwnerPermissions(t *testing.T) {
	t.Parallel()
	cfg, pool := newDatabase(t)
	handler := newRouter(t, cfg, pool, &mail.Fake{}, newStore(t))
	org := newOrg(t, pool, "Org", app.OWNER_ROLE, app.NotesRead)
	org.addMember(t, pool, user(t, pool, USER_EMAIL))
	member := in(t, pool, org.scope, func(s app.Session) (uuid.UUID, error) {
		roles, err := auth.PostgresAccess{}.RolesCreate(s, []auth.RoleCreate{{Name: "member"}})
		if err != nil {
			return uuid.Nil, err
		}
		return roles[0].Id, nil
	})
	in(t, pool, org.scope, exec("insert into memberships(user_id, role_id) values ($1, $2)", user(t, pool, "bob@example.com"), member))
	in(t, pool, org.scope, exec("delete from permissions where name != $1", string(app.NotesRead)))
	ada := signIn(t, handler, pool, USER_EMAIL, org.id)
	bob := signIn(t, handler, pool, "bob@example.com", org.id)
	expect(t, upload(ada, BASE_URL, "text/plain", []byte("x")), http.StatusForbidden, "", "Missing required permission: 'files.write'")

	// twice, as each start does it
	for range 2 {
		if err := migrations.Run(context.Background(), migrations.Files(), databaseURL, cfg.AppDb, false, "", app.SyncOwnerPermissions); err != nil {
			t.Fatal(err)
		}
	}
	if w := upload(ada, BASE_URL, "text/plain", []byte("x")); w.Code != http.StatusCreated {
		t.Fatalf("the owner's upload: %d %s", w.Code, w.Body.String())
	}
	expect(t, upload(bob, BASE_URL, "text/plain", []byte("x")), http.StatusForbidden, "", "Missing required permission: 'files.write'")
}

// an upload refused after its form was parsed leaves no temporary file. Not parallel: it sets TMPDIR
func TestFileUploadRefusedLeavesNoTemporaryFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	handler, pool := newOrgApp(t)
	org := newOrg(t, pool, "Org", "member", app.FilesWrite)
	org.addMember(t, pool, user(t, pool, USER_EMAIL))
	ada := signIn(t, handler, pool, USER_EMAIL, org.id)
	body := bytes.Repeat([]byte("x"), 2*app.FILE_FORM_MEMORY_BYTES)
	expect(t, uploadTo(ada, app.R_FILES+"?x=%zz", BASE_URL, "text/plain", body), http.StatusBadRequest, "", "multipart/form-data")
	left, err := filepath.Glob(filepath.Join(dir, "multipart-*"))
	if err != nil || len(left) > 0 {
		t.Fatalf("temporary files left: %v, %v", left, err)
	}
}

// uploads need a member of an org whose role holds FilesWrite, from the app's origin, within FILE_MAX_BYTES, with a file
func TestFileUploadRefused(t *testing.T) {
	t.Parallel()
	handler, pool := newOrgApp(t)
	org := newOrg(t, pool, "Org", "member", app.FilesRead, app.FilesWrite)
	org.addMember(t, pool, user(t, pool, USER_EMAIL))
	user(t, pool, "nobody@example.com")
	ada := signIn(t, handler, pool, USER_EMAIL, org.id)

	expect(t, upload(newBrowser(t, handler), BASE_URL, "text/plain", []byte("x")), http.StatusUnauthorized, "", "invalid credentials")
	expect(t, upload(signIn(t, handler, pool, "nobody@example.com", uuid.Nil), BASE_URL, "text/plain", []byte("x")),
		http.StatusForbidden, "", "aren't a member")
	expect(t, upload(ada, "https://elsewhere.test", "text/plain", []byte("x")), http.StatusForbidden, "", "app's own pages")
	expect(t, upload(ada, BASE_URL, "application/octet-stream", bytes.Repeat([]byte("x"), app.FILE_MAX_BYTES+1)),
		http.StatusRequestEntityTooLarge, "", "at most 10 MB")
	expect(t, ada.do(http.MethodPost, app.R_FILES, map[string][]string{"file": {"not a file"}}), http.StatusBadRequest, "", "multipart/form-data")

	// a file just under the limit goes up, its content type the default when the upload's doesn't parse
	body := bytes.Repeat([]byte("y"), app.FILE_MAX_BYTES-1024)
	w := upload(ada, BASE_URL, "not a type", body)
	var uploaded app.UploadedFile
	if err := json.Unmarshal(w.Body.Bytes(), &uploaded); err != nil || w.Code != http.StatusCreated {
		t.Fatalf("upload: %d %s", w.Code, w.Body.String())
	}
	if uploaded.ContentType != app.FILE_CONTENT_TYPE {
		t.Fatalf("content type = %q", uploaded.ContentType)
	}
	w = ada.do(http.MethodGet, uploaded.Url, nil)
	got, _ := io.ReadAll(w.Body)
	if w.Code != http.StatusOK || !bytes.Equal(got, body) || w.Header().Get("Content-Type") != app.FILE_CONTENT_TYPE {
		t.Fatalf("download: %d, %d bytes, %q", w.Code, len(got), w.Header().Get("Content-Type"))
	}
}
