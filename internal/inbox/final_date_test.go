package inbox

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// renderLater drops a film whose file time is weeks after the trip it shows.
func (e *editEnv) renderLater(t *testing.T, name, content string) {
	t.Helper()
	e.render(t, name, content)
	later := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	if err := os.Chtimes(filepath.Join(e.box, name), later, later); err != nil {
		t.Fatal(err)
	}
}

func datedManifest(filmDate string) string {
	return `{"version":"1","project_name":"holiday","film_date":"` + filmDate + `","files":["A001.mp4"]}`
}

func TestFinalFiledUnderItsFilmDate(t *testing.T) {
	e := newFinalEnv(t)
	clip := e.clip(t, "A001.mp4")
	e.renderLater(t, "trip.mp4", "the film")
	write(t, filepath.Join(e.box, "trip.dam.json"), datedManifest("2026-08-14"))
	e.poll(t, 4)

	film := e.archived(t, "finals", "2026", "2026-08-14", "trip.mp4")
	e.archived(t, "finals", "2026", "2026-08-14", "trip.dam.json")
	if got := e.usedIn(t, film.ID); !slices.Equal(got, []int64{clip.ID}) {
		t.Fatalf("clips = %v, want %d", got, clip.ID)
	}
}

func TestFinalWithoutFilmDateUsesTheFileTime(t *testing.T) {
	e := newFinalEnv(t)
	e.renderLater(t, "trip.mp4", "the film")
	e.manifest(t, "trip.dam.json", "A001.mp4")
	e.poll(t, 4)

	e.archived(t, "finals", "2026", "2026-09-20", "trip.mp4")
}

func TestFinalWithABadFilmDateFailsUntilCorrected(t *testing.T) {
	for _, bad := range []string{"2026-02-30", "14.08.2026"} {
		t.Run(bad, func(t *testing.T) {
			e := newFinalEnv(t)
			e.clip(t, "A001.mp4")
			before := e.files(t, e.archive)
			e.renderLater(t, "trip.mp4", "the film")
			write(t, filepath.Join(e.box, "trip.dam.json"), datedManifest(bad))
			e.poll(t, 4)

			var failed int
			for _, item := range e.items(t) {
				if item.FileName != "trip.mp4" {
					continue
				}
				if item.State != StateFailed || item.Reason.String != ReasonFilingFailed {
					t.Fatalf("item = %+v", item)
				}
				failed++
			}
			if failed != 1 {
				t.Fatalf("items = %+v", e.items(t))
			}
			if got := e.files(t, e.archive); !slices.Equal(got, before) {
				t.Fatalf("archive = %v, want %v", got, before)
			}

			write(t, filepath.Join(e.box, "trip.dam.json"), datedManifest("2026-08-14"))
			e.poll(t, 4)
			e.archived(t, "finals", "2026", "2026-08-14", "trip.mp4")
		})
	}
}

func TestFinalKeepsItsVersionFieldsInTheArchivedManifest(t *testing.T) {
	e := newFinalEnv(t)
	data := "{\"version\": \"1\", \"project_name\": \"holiday\",\n" +
		"  \"film_id\": \"bali-2026\", \"version_label\": \"vertical\"}\n"
	e.renderLater(t, "trip.mp4", "the film")
	write(t, filepath.Join(e.box, "trip.dam.json"), data)
	e.poll(t, 4)

	filed, err := e.db.Reader.GetLiveNodeByPath(context.Background(),
		filepath.Join(e.archive, "finals", "2026", "2026-09-20", "trip.dam.json"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filed.FilePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != data {
		t.Fatalf("archived manifest = %q", got)
	}
}
