package browser

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestChatWindowBoundary(t *testing.T) {
	prefix := "/chats/" + strings.Repeat("e", 32)
	visibility := `{"device":"` + deviceID + `","hidden":true}`
	dir := localService(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /chats", "POST /chats", "POST " + prefix + "/name", "DELETE " + prefix,
			"POST " + prefix + "/messages", "POST " + prefix + "/answer", "GET " + prefix + "/events":
			io.WriteString(w, "{}")
		case "GET " + prefix + "/status":
			w.Header().Set("KiteHop-Chats", "1")
			io.WriteString(w, `{"address":"127.0.0.1:2345"}`)
		case "POST " + prefix + "/leave", "POST " + prefix + "/dissolve":
			if b, err := io.ReadAll(r.Body); err != nil || string(b) != actionBody {
				t.Error("lost chat identity")
			}
			io.WriteString(w, `{"cleanup":true}`)
		case "POST " + prefix + "/visibility":
			if b, err := io.ReadAll(r.Body); err != nil || string(b) != visibility {
				t.Error("lost visibility choice or local identity")
			}
			io.WriteString(w, "{}")
		case "POST " + prefix + "/files":
			if b, err := io.ReadAll(r.Body); err != nil || string(b) != "data" {
				t.Error("upload was redirected")
			}
			io.WriteString(w, "{}")
		case "HEAD " + prefix + "/files/" + fileID + "/content", "GET " + prefix + "/files/" + fileID + "/content":
			if r.URL.Query().Get("device") != deviceID {
				t.Error("lost device")
			}
			w.Header().Set("Content-Disposition", `attachment; filename="a.txt"`)
			w.Header().Set("Content-Length", "4")
			if r.Method == "GET" {
				io.WriteString(w, "data")
			}
		default:
			t.Error("unexpected service route", r.Method, r.URL.Path)
		}
	})
	s := window(t, t.Context(), dir)
	auth := login(t, s)
	for _, action := range []string{"/leave", "/dissolve", "/visibility"} {
		body, want := actionBody, `{"cleanup":true}`
		if action == "/visibility" {
			body, want = visibility, "{}"
		}
		path := "/api" + prefix + action
		perform(t, request(t, s, "POST", path, body, nil), 403)
		res := perform(t, request(t, s, "POST", path, body, auth), 200)
		if b, err := io.ReadAll(res.Body); err != nil || string(b) != want {
			t.Error("lost chat action result")
		}
		for _, method := range []string{"GET", "DELETE"} {
			perform(t, request(t, s, method, path, "", auth), 404)
		}
		for _, bad := range []string{action, prefix + prefix + action, prefix + action + "?extra=true"} {
			perform(t, request(t, s, "POST", "/api"+bad, body, auth), 404)
		}
	}
	for _, route := range []string{"GET /chats", "POST /chats", "POST " + prefix + "/name", "DELETE " + prefix,
		"POST " + prefix + "/messages", "POST " + prefix + "/answer", "GET " + prefix + "/events", "GET " + prefix + "/addresses"} {
		method, path, _ := strings.Cut(route, " ")
		perform(t, request(t, s, method, "/api"+path, "", nil), 403)
		perform(t, request(t, s, method, "/api"+path, "", auth), 200)
	}
	if perform(t, request(t, s, "GET", "/api"+prefix+"/status", "", auth), 200).Header.Get("KiteHop-Chats") != "1" {
		t.Fatal("missing capability")
	}
	for _, bad := range []string{"/chats/3/status", prefix + "/chats", prefix + prefix + "/messages", prefix + "/../status", prefix + "//files", prefix + "/stop", prefix + "/files/" + fileID + "/content", strings.ToUpper(prefix) + "/events", prefix + "/download/t", prefix + "/media/t", "/chats?scope=bad"} {
		for _, method := range []string{"GET", "POST", "DELETE"} {
			perform(t, request(t, s, method, "/api"+bad, "", auth), 404)
		}
	}
	req := request(t, s, "POST", "/api"+prefix+"/files", "data", auth)
	req.Header.Set("Content-Type", "application/octet-stream")
	perform(t, req, 200)
	path := "/api" + prefix + "/files/" + fileID
	res := perform(t, request(t, s, "POST", path+"/export", actionBody, auth), 200)
	var body struct{ URL string }
	if json.NewDecoder(res.Body).Decode(&body) != nil || !strings.HasPrefix(body.URL, "/api/download/") {
		t.Fatal("bad ticket")
	}
	perform(t, request(t, s, "GET", body.URL, "", auth), 200)
	res = perform(t, request(t, s, "POST", path+"/preview", `{"device":"`+deviceID+`","mode":"bytes"}`, auth), 200)
	if b, err := io.ReadAll(res.Body); err != nil || string(b) != "data" {
		t.Fatal("wrong preview")
	}
}

func TestRestoreScope(t *testing.T) {
	prefix := "/chats/" + strings.Repeat("c", 32)
	path := prefix + "/restore"
	body := `{"device":"` + deviceID + `","replacement":"` + strings.Repeat("f", 64) + `","dismiss":true}`
	dir := localService(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != path || r.URL.RawQuery != "" {
			t.Errorf("unexpected route %s", r.URL)
		}
		if r.Method == "GET" {
			io.WriteString(w, `{"requests":[]}`)
			return
		}
		if data, err := io.ReadAll(r.Body); err != nil || r.Method != "POST" || string(data) != body {
			t.Error("incorrect restore request")
		}
		io.WriteString(w, "{}")
	})
	s := window(t, t.Context(), dir)
	auth := login(t, s)
	for _, method := range []string{"GET", "POST"} {
		input, want := "", `{"requests":[]}`
		if method == "POST" {
			input, want = body, "{}"
		}
		perform(t, request(t, s, method, "/api"+path, input, nil), 403)
		res := perform(t, request(t, s, method, "/api"+path, input, auth), 200)
		if data, err := io.ReadAll(res.Body); err != nil || string(data) != want {
			t.Error("incorrect restore response")
		}
		for _, bad := range []string{"/restore", "/chats/3/restore", prefix + path, path + "/more", path + "?scope=bad"} {
			perform(t, request(t, s, method, "/api"+bad, input, auth), 404)
		}
	}
	perform(t, request(t, s, "DELETE", "/api"+path, "", auth), 404)
}
