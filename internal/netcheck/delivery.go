package netcheck

import (
	"bytes"
	"context"
	"encoding/json"
	"image/png"
	"net"
	"net/http"

	"regexp"
	"strings"
	"time"

	"vetra/internal/core"
)

const PlaceIcon = "https://thumbnails.roblox.com/v1/places/gameicons?placeIds=155615604&returnPolicy=PlaceHolder&size=150x150&format=Png&isCircular=false"

var previewURL = regexp.MustCompile("^https://tr[.]rbxcdn[.]com/[A-Za-z0-9._~/-]{1,512}$")

// A thumbnail response is metadata. Never follow a server-supplied link
// outside the one public image CDN, even if the metadata says "Completed".
func IconURL(data []byte) string {
	var reply struct {
		Data []struct {
			TargetID int64
			State    string
			ImageURL string
		}
	}
	if json.Unmarshal(data, &reply) != nil || len(reply.Data) != 1 {
		return ""
	}
	item := reply.Data[0]
	if item.TargetID != 155615604 || item.State != "Completed" || !previewURL.MatchString(item.ImageURL) || strings.Contains(item.ImageURL, "..") {
		return ""
	}
	return item.ImageURL
}

func CompletePNG(data []byte, size int) bool {
	if len(data) < 128 || !bytes.HasSuffix(data, []byte("IEND\xae\x42\x60\x82")) {
		return false
	}
	info, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || info.Width != size || info.Height != size {
		return false
	}
	_, err = png.Decode(bytes.NewReader(data))
	return err == nil
}

func settingsJSON(data []byte) bool {
	var settings struct{ ApplicationSettings map[string]json.RawMessage }
	return json.Unmarshal(data, &settings) == nil && len(settings.ApplicationSettings) > 0
}

// Streaming playlists require a channel and a short-lived access token.
// Check TLS to the playlist service and a full public CDN transfer instead.
// No account, video, access token or channel name is needed for this test.
func twitchCheck(ctx context.Context, client *http.Client, ep endpoint, exclude []string, dial dialTCP) (result core.Check) {
	result.ID = ep.id
	if core.Matches("usher.ttvnw.net", exclude) || core.Matches("static-cdn.jtvnw.net", exclude) || core.Matches("www.twitch.tv", exclude) {
		result.Ignored = true
		return
	}
	start := time.Now()
	defer func() { result.MS = max(1, int(time.Since(start).Milliseconds())) }()
	tlsCheck := site(ctx, "usher.ttvnw.net", net.DefaultResolver.LookupNetIP, dial)
	if !tlsCheck.OK {
		tlsCheck.ID = ep.id
		return tlsCheck
	}
	return probe(ctx, client, ep, exclude)
}
