// Package config is what the app is started with, all from the environment. Secrets stay here and in the
// services that use them: nothing prints them.
package config

import (
	"cmp"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// Config is every setting. An optional service's is empty when it isn't set up, and otherwise whole.
type Config struct {
	DataDir   string // Where the database lives.
	Port      string
	PublicURL string // This app's own address, needed for YouTube's sign-in.
	TimeZone  string // Decides when a day starts. The time package reads it itself.

	BookOrbit     BookOrbit
	Google        Google
	HomeAssistant Service
	Karakeep      Service
	KarakeepTabs  Service // A second account on the same server, which browser tabs are synced to.
	Miniflux      Service
	OpenAI        OpenAI
	Redlib        Redlib
}

// Service is where the app reaches a service, and its key there.
type Service struct{ URL, Key string }

// BookOrbit is reached by the app at URL, and by the reader's browser at PublicURL.
type BookOrbit struct{ URL, PublicURL, Key string }

// Google is the OAuth client for YouTube.
type Google struct{ ID, Secret string }

// OpenAI is an OpenAI-compatible API and the model to ask.
type OpenAI struct{ URL, Key, Model string }

// Redlib is reached by the app at URL, and by the reader's browser at PublicURL.
type Redlib struct{ URL, PublicURL string }

// Load reads the settings with getenv, such as os.Getenv. Its error names every setting that is missing,
// including those an optional service needs once it is chosen, but never a value.
func Load(getenv func(string) string) (Config, error) {
	required, failed := requiring(getenv)
	c := Config{
		DataDir:  required("DATA_DIR"),
		Port:     cmp.Or(getenv("PORT"), "8080"),
		Redlib:   Redlib{PublicURL: required("REDLIB_PUBLIC_URL"), URL: required("REDLIB_URL")},
		TimeZone: required("TZ"),
	}
	if getenv("BOOKORBIT_URL") != "" {
		c.BookOrbit = BookOrbit{Key: required("BOOKORBIT_API_KEY"), PublicURL: required("BOOKORBIT_PUBLIC_URL"), URL: required("BOOKORBIT_URL")}
	}
	if getenv("HOME_ASSISTANT_URL") != "" {
		c.HomeAssistant = Service{Key: required("HOME_ASSISTANT_TOKEN"), URL: required("HOME_ASSISTANT_URL")}
	}
	if getenv("KARAKEEP_URL") != "" {
		c.Karakeep = Service{Key: required("KARAKEEP_API_KEY"), URL: required("KARAKEEP_URL")}
		if key := getenv("KARAKEEP_TABS_API_KEY"); key != "" {
			c.KarakeepTabs = Service{Key: key, URL: c.Karakeep.URL}
		}
	}
	if getenv("MINIFLUX_URL") != "" {
		c.Miniflux = Service{Key: required("MINIFLUX_API_KEY"), URL: required("MINIFLUX_URL")}
	}
	c.OpenAI = openAI(getenv, required)
	if getenv("GOOGLE_CLIENT_ID") != "" {
		c.Google = Google{ID: required("GOOGLE_CLIENT_ID"), Secret: required("GOOGLE_CLIENT_SECRET")}
		c.PublicURL = required("PUBLIC_URL")
	}
	// The time package would use UTC without a word, for one that is missing too.
	if zone := strings.TrimPrefix(c.TimeZone, ":"); !filepath.IsAbs(zone) {
		if _, err := time.LoadLocation(zone); err != nil {
			*failed = append(*failed, errors.New("TZ is not a time zone's name, such as Australia/Sydney"))
		}
	}
	return c, errors.Join(*failed...)
}

// LoadOpenAI reads only the settings of a model, which can all be missing.
func LoadOpenAI(getenv func(string) string) (OpenAI, error) {
	required, failed := requiring(getenv)
	return openAI(getenv, required), errors.Join(*failed...)
}

func openAI(getenv, required func(string) string) OpenAI {
	if getenv("OPENAI_BASE_URL") == "" {
		return OpenAI{}
	}
	return OpenAI{Key: required("OPENAI_API_KEY"), Model: required("OPENAI_MODEL"), URL: required("OPENAI_BASE_URL")}
}

// requiring reads settings, and notes those that are missing.
func requiring(getenv func(string) string) (required func(string) string, failed *[]error) {
	failed = new([]error)
	return func(name string) string {
		value := getenv(name)
		if value == "" {
			*failed = append(*failed, fmt.Errorf("%s is required", name))
		}
		return strings.TrimRight(value, "/")
	}, failed
}
