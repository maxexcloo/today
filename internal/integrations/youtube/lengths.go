package youtube

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/maxexcloo/today/internal/store"
)

const (
	lengthsAsked = 50 // At once, which costs 1 unit of the daily allowance.
	lengthsRead  = 3 * lengthsAsked
)

// duration is how YouTube gives a length, such as PT1H2M3S. Only the longest have weeks or days.
var duration = regexp.MustCompile(`^P(?:(\d{1,6})W)?(?:(\d{1,6})D)?(?:T(?:(\d{1,6})H)?(?:(\d{1,6})M)?(?:(\d{1,6})S)?)?$`)

// seconds is a length YouTube gave, or 0 when it is none.
func seconds(length string) int {
	total := 0
	for n, part := range duration.FindStringSubmatch(length) {
		if n > 0 && part != "" {
			count, _ := strconv.Atoi(part)
			total += count * []int{7 * 24 * 60 * 60, 24 * 60 * 60, 60 * 60, 60, 1}[n-1]
		}
	}
	return total
}

// ReadLengths asks how long the newest videos are that it was never asked about. One it gives no length of, as it
// is live or was deleted, isn't asked about again.
func (y *Service) ReadLengths(ctx context.Context) error {
	addresses, err := y.store.VideosWithoutLength(ctx, lengthsRead)
	if err != nil {
		return err
	}
	for chunk := range slices.Chunk(addresses, lengthsAsked) {
		lengths, videos := map[string]int{}, []string{}
		for _, address := range chunk {
			lengths[address] = 0
			if video := (store.Item{URL: address}).Video(); video != "" && !slices.Contains(videos, video) {
				videos = append(videos, video)
			}
		}
		found := map[string]int{}
		if len(videos) > 0 {
			if found, err = y.lengths(ctx, videos); err != nil {
				return err
			}
		}
		for address := range lengths {
			lengths[address] = found[store.Item{URL: address}.Video()]
		}
		if err := y.store.SetVideoLengths(ctx, lengths); err != nil {
			return err
		}
	}
	return nil
}

// lengths are those of the videos YouTube has, by their IDs.
func (y *Service) lengths(ctx context.Context, videos []string) (map[string]int, error) {
	var answer struct {
		Items []struct {
			ID             string
			ContentDetails struct{ Duration string }
		}
	}
	if err := y.call(ctx, http.MethodGet, "/videos?part=contentDetails&id="+url.QueryEscape(strings.Join(videos, ",")), nil, &answer); err != nil {
		return nil, err
	}
	if answer.Items == nil {
		return nil, errors.New("YouTube gave no lengths of videos")
	}
	found := map[string]int{}
	for _, i := range answer.Items {
		found[i.ID] = seconds(i.ContentDetails.Duration)
	}
	return found, nil
}
