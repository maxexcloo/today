package config

import (
	"maps"
	"strings"
	"testing"
)

var least = map[string]string{"DATA_DIR": "/data", "REDLIB_PUBLIC_URL": "https://reddit.example/", "REDLIB_URL": "http://redlib:8080/", "TZ": "Australia/Sydney"}

func load(more map[string]string) (Config, error) {
	all := maps.Clone(least)
	maps.Copy(all, more)
	return Load(func(name string) string { return all[name] })
}

func TestOptionalServicesAreLeftOut(t *testing.T) {
	c, err := load(nil)
	want := Config{DataDir: "/data", Port: "8080", Redlib: Redlib{PublicURL: "https://reddit.example", URL: "http://redlib:8080"}, TimeZone: "Australia/Sydney"}
	if err != nil || c != want {
		t.Errorf("got %+v, %v", c, err)
	}
	// A key without its service does nothing.
	if c, err := load(map[string]string{"BOOKORBIT_API_KEY": "k", "BOOKORBIT_PUBLIC_URL": "https://books.example", "GOOGLE_CLIENT_SECRET": "s", "HOME_ASSISTANT_TOKEN": "t", "KARAKEEP_API_KEY": "k", "KARAKEEP_TABS_API_KEY": "k", "MINIFLUX_API_KEY": "k", "OPENAI_API_KEY": "k", "OPENAI_MODEL": "m", "PUBLIC_URL": "https://today.example"}); err != nil || c != want {
		t.Errorf("got %+v, %v", c, err)
	}
	// Neither does an empty key for the second account.
	want.Karakeep = Service{Key: "k", URL: "https://karakeep.example"}
	if c, err := load(map[string]string{"KARAKEEP_API_KEY": "k", "KARAKEEP_TABS_API_KEY": "", "KARAKEEP_URL": "https://karakeep.example"}); err != nil || c != want {
		t.Errorf("got %+v, %v", c, err)
	}
}

func TestEverySettingIsRead(t *testing.T) {
	c, err := load(map[string]string{
		"BOOKORBIT_API_KEY": "four", "BOOKORBIT_PUBLIC_URL": "https://books.example/", "BOOKORBIT_URL": "http://bookorbit:3000/",
		"GOOGLE_CLIENT_ID": "id", "GOOGLE_CLIENT_SECRET": "secret", "HOME_ASSISTANT_TOKEN": "five", "HOME_ASSISTANT_URL": "http://homeassistant:8123/", "KARAKEEP_API_KEY": "one", "KARAKEEP_TABS_API_KEY": "six", "KARAKEEP_URL": "https://karakeep.example/",
		"MINIFLUX_API_KEY": "two", "MINIFLUX_URL": "https://miniflux.example", "OPENAI_API_KEY": "three", "OPENAI_BASE_URL": "https://ai.example/v1/", "OPENAI_MODEL": "model",
		"PORT": "9000", "PUBLIC_URL": "https://today.example/", "TZ": "Europe/London",
	})
	want := Config{
		DataDir: "/data", Port: "9000", PublicURL: "https://today.example", TimeZone: "Europe/London",
		BookOrbit: BookOrbit{Key: "four", PublicURL: "https://books.example", URL: "http://bookorbit:3000"},
		Google:    Google{ID: "id", Secret: "secret"}, HomeAssistant: Service{Key: "five", URL: "http://homeassistant:8123"}, Karakeep: Service{Key: "one", URL: "https://karakeep.example"}, KarakeepTabs: Service{Key: "six", URL: "https://karakeep.example"}, Miniflux: Service{Key: "two", URL: "https://miniflux.example"},
		OpenAI: OpenAI{Key: "three", Model: "model", URL: "https://ai.example/v1"}, Redlib: Redlib{PublicURL: "https://reddit.example", URL: "http://redlib:8080"},
	}
	if err != nil || c != want {
		t.Errorf("got %+v, %v", c, err)
	}
}

func TestMissingSettingsAreNamed(t *testing.T) {
	for _, test := range []struct {
		given map[string]string
		want  string
	}{
		{map[string]string{"DATA_DIR": ""}, "DATA_DIR"},
		{map[string]string{"REDLIB_URL": "", "REDLIB_PUBLIC_URL": ""}, "REDLIB_PUBLIC_URL REDLIB_URL"},
		{map[string]string{"TZ": ""}, "TZ"},
		{map[string]string{"BOOKORBIT_URL": "secret"}, "BOOKORBIT_API_KEY BOOKORBIT_PUBLIC_URL"},
		{map[string]string{"BOOKORBIT_URL": "secret", "BOOKORBIT_API_KEY": "secret"}, "BOOKORBIT_PUBLIC_URL"},
		{map[string]string{"HOME_ASSISTANT_URL": "secret"}, "HOME_ASSISTANT_TOKEN"},
		{map[string]string{"KARAKEEP_URL": "secret"}, "KARAKEEP_API_KEY"},
		{map[string]string{"MINIFLUX_URL": "secret"}, "MINIFLUX_API_KEY"},
		{map[string]string{"OPENAI_BASE_URL": "secret"}, "OPENAI_API_KEY OPENAI_MODEL"},
		{map[string]string{"OPENAI_BASE_URL": "secret", "OPENAI_API_KEY": "secret"}, "OPENAI_MODEL"},
		{map[string]string{"GOOGLE_CLIENT_ID": "secret"}, "GOOGLE_CLIENT_SECRET PUBLIC_URL"},
		{map[string]string{"GOOGLE_CLIENT_ID": "secret", "GOOGLE_CLIENT_SECRET": "secret"}, "PUBLIC_URL"},
	} {
		_, err := load(test.given)
		if err == nil {
			t.Errorf("%v was enough", test.given)
			continue
		}
		var names []string
		for _, line := range strings.Split(err.Error(), "\n") {
			names = append(names, strings.TrimSuffix(line, " is required"))
		}
		if got := strings.Join(names, " "); got != test.want {
			t.Errorf("%v: got %q", test.given, got)
		}
	}
}

func TestTimeZoneMustBeKnown(t *testing.T) {
	for zone, known := range map[string]bool{"": false, "UTC": true, ":Australia/Sydney": true, "/etc/localtime": true, "Australia/Sidney": false} {
		if _, err := load(map[string]string{"TZ": zone}); (err == nil) != known {
			t.Errorf("%q: got %v", zone, err)
		}
	}
}
