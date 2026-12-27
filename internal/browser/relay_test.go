package browser

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/kitehop-app/kitehop/internal/api"
)

func TestRelayBridge(t *testing.T) {
	prefix := "/chats/" + strings.Repeat("e", 32)
	dir := localService(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET " + prefix + "/relay", "POST " + prefix + "/relay/take", "POST " + prefix + "/relay/send", "POST " + prefix + "/relay/dismiss":
		default:
			t.Errorf("unintended route %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("X-KiteHop") != "" || r.Header.Get("Cookie") != "" {
			t.Error("forwarded window secrets")
		}
		io.Copy(io.Discard, r.Body)
		io.WriteString(w, "{}")
	})
	s := window(t, t.Context(), dir)
	auth := login(t, s)
	path := "/api" + prefix + "/relay"
	perform(t, request(t, s, "GET", path, "", nil), 403)
	perform(t, request(t, s, "GET", path, "", auth), 200)
	perform(t, request(t, s, "POST", path, "{}", auth), 404)
	for _, verb := range []string{"send", "take", "dismiss"} {
		url := path + "/" + verb
		perform(t, request(t, s, "GET", url, "", auth), 404)
		perform(t, request(t, s, "POST", url, "{}", nil), 403)
		perform(t, request(t, s, "POST", url, "{}", auth), 200)
		n := api.MaxRelayAction
		if verb == "send" {
			n = api.MaxRelayBody
		}
		for _, size := range []int{n, n + 1} {
			for _, chunked := range []bool{false, true} {
				r := request(t, s, "POST", url, strings.Repeat("x", size), auth)
				if chunked {
					r.ContentLength = -1
				}
				want := 200
				if size > n {
					want = 413
				}
				perform(t, r, want)
			}
		}
	}
}
