package rates

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFixtureHasTwelveMonthsOfEachIndex(t *testing.T) {
	rates, err := Fixture{}.Fetch(context.Background())
	require.NoError(t, err)

	months := map[Index]int{}
	for _, r := range rates {
		months[r.Index]++
	}
	assert.Equal(t, map[Index]int{CDI: 12, IPCA: 12}, months)
}

func TestBCBReadsTheMonthlySeries(t *testing.T) {
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path+"?"+r.URL.RawQuery)
		_, _ = w.Write([]byte(`[{"data":"01/09/2026","valor":"1.06"},{"data":"01/10/2026","valor":"-0.04"}]`))
	}))
	defer server.Close()

	rates, err := NewBCB(server.URL + "/").Fetch(context.Background())
	require.NoError(t, err)

	assert.Equal(t, []string{
		"/dados/serie/bcdata.sgs.4391/dados/ultimos/24?formato=json",
		"/dados/serie/bcdata.sgs.433/dados/ultimos/24?formato=json",
	}, paths)
	assert.Equal(t, []Rate{
		{Index: CDI, Month: "2026-09", Rate: "1.06"},
		{Index: CDI, Month: "2026-10", Rate: "-0.04"},
		{Index: IPCA, Month: "2026-09", Rate: "1.06"},
		{Index: IPCA, Month: "2026-10", Rate: "-0.04"},
	}, rates)
}

func TestBCBFailsOnABadAnswer(t *testing.T) {
	for name, handler := range map[string]http.HandlerFunc{
		"status 500":           func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) },
		"corpo que não é JSON": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>")) },
		"data fora do formato": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`[{"data":"2026-10-01","valor":"1.0"}]`))
		},
	} {
		server := httptest.NewServer(handler)
		_, err := NewBCB(server.URL).Fetch(context.Background())
		assert.Error(t, err, name)
		server.Close()
	}
}
