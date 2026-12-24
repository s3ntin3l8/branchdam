package httpapi

import (
	"archive/zip"
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/s3ntin3l8/branchdam/internal/audit"
	"github.com/s3ntin3l8/branchdam/internal/clock"
	"github.com/s3ntin3l8/branchdam/internal/db/sqlcgen"
	"github.com/s3ntin3l8/branchdam/internal/fields"
	"github.com/s3ntin3l8/branchdam/internal/metadata"
)

// The metadata export (docs/operations.md "Exporting metadata"): the curated
// metadata of the assets a filter or selection names, streamed as CSV or as a
// ZIP of standalone XMP sidecars. Nothing here writes next to an original;
// writing the same XMP beside the files is the opt-in sidecar write-back
// (issue #745) and reuses internal/metadata's namespace and write marker.

const (
	// exportPageSize bounds how many assets are read (and enriched) at a
	// time, so memory stays flat while the response streams.
	exportPageSize = 200
	// maxExportSelection caps the ids= selection, so one request cannot ask
	// the server to look up an unbounded id list. The asset list's export
	// menu mirrors it as MAX_EXPORT_SELECTION in web/src/lib/metadataExport.ts;
	// keep the two in sync.
	maxExportSelection = 1000

	exportCSVContentType = "text/csv; charset=utf-8"
	exportZIPContentType = "application/zip"

	// exportCSVCompletePrefix begins the CSV's final line, a comment (not a
	// data row) that a complete export always ends with and a cut-off one
	// never does. It names the expected asset count, so a consumer can also
	// tell rows were lost in transit. Documented in docs/operations.md.
	exportCSVCompletePrefix = "# branchdam export complete"
)

// errExportShuttingDown ends a stream because the server is shutting down, not
// because the export failed. Callers still leave the output visibly truncated
// (no CSV completion marker, an unterminated ZIP) -- the client must not get a
// short export that looks complete -- but it is an ordinary restart, not an
// error worth a stack of error logs.
var errExportShuttingDown = errors.New("metadata export: server shutting down")

// exportCSVHeader is the CSV column order. Documented in
// docs/operations.md, which the export's tests also assert.
var exportCSVHeader = []string{
	"path",
	"storage_location",
	"captured_at_utc",
	"captured_at_local",
	"camera",
	"rating",
	"label",
	"title",
	"caption",
	"tags",
	"people",
	"place",
	"gps",
	"master_path",
}

// ExportMetadataInput is the export routes' query surface: every filter the
// asset list accepts (embedded ListAssetsInput), plus an explicit selection.
// limit/offset are ignored -- an export is never truncated to a page.
type ExportMetadataInput struct {
	ListAssetsInput
	// IDs selects explicit assets by media-node id, comma-separated (the
	// asset list's current selection). It replaces the filter params, which
	// the selection already reflects: pass filters or ids, not both. The
	// maxLength below is mirrored as MAX_EXPORT_IDS_LENGTH in
	// web/src/lib/metadataExport.ts; keep the two in sync.
	IDs string `query:"ids" maxLength:"8192" doc:"comma-separated asset ids; selects exactly these assets instead of the filter params"`
}

// exportPlan is what one export streams: either the asset-list filters or an
// explicit selection, plus the storage locations every row names.
type exportPlan struct {
	f assetFilters
	// bySelection is true when the request named ids: selectionNodes holds
	// exactly the assets to export, in the caller's order.
	bySelection    bool
	selectionNodes []sqlcgen.MediaNode
	total          int64
	locations      map[int64]sqlcgen.StorageLocation
}

// exportRow is one asset's curated metadata, the shape both output formats
// render.
type exportRow struct {
	node         sqlcgen.MediaNode
	locationName string
	rootPath     string
	fieldValues  map[string]string
	tags         []string
	people       []string
	places       []string
	geo          *exportGeo
	// captureOffset is EXIF:OffsetTimeOriginal ("+02:00"), the only zone
	// marker a scan persists; empty means the local capture time is unknown.
	captureOffset string
	masterPath    string
}

// exportGeo is the effective point and resolved place of an asset
// (node_locations).
type exportGeo struct {
	lat, lon              float64
	country, admin1, city string
}

// handleExportMetadataCSV streams the filtered or selected assets' curated
// metadata as CSV.
func (s *Server) handleExportMetadataCSV(ctx context.Context, in *ExportMetadataInput) (*huma.StreamResponse, error) {
	plan, err := s.prepareMetadataExport(ctx, in, "csv")
	if err != nil {
		return nil, err
	}
	return &huma.StreamResponse{Body: func(hctx huma.Context) { //nolint:contextcheck // the stream runs under hctx, not the handler ctx
		clearExportWriteDeadline(hctx)
		hctx.SetHeader("Content-Type", exportCSVContentType)
		hctx.SetHeader("Content-Disposition", `attachment; filename="`+exportFilename("csv")+`"`)
		w := csv.NewWriter(hctx.BodyWriter())
		if err := w.Write(exportCSVHeader); err != nil {
			s.log.Error("metadata export: write csv header", "err", err)
			return
		}
		err := s.forEachExportPage(hctx.Context(), plan, func(rows []exportRow) error {
			for _, row := range rows {
				if err := w.Write(row.csvRecord()); err != nil {
					return err
				}
			}
			w.Flush()
			return w.Error()
		})
		w.Flush()
		if err == nil {
			err = w.Error()
		}
		if err != nil {
			// The status line and headers are already on the wire, so the
			// completion marker below is what tells the caller the export
			// ended early: without it, a body cut off at a row boundary
			// looks exactly like a complete one.
			s.logExportStreamError("csv", err)
			return
		}
		// A plain comment line, so it is not read as an asset row:
		// "# branchdam export complete: assets=2". Only a complete stream
		// reaches this point.
		if _, werr := fmt.Fprintf(hctx.BodyWriter(), "%s: assets=%d\n", exportCSVCompletePrefix, plan.total); werr != nil {
			s.log.Error("metadata export: write csv completion marker", "err", werr)
		}
	}}, nil
}

// handleExportMetadataXMP streams one standalone XMP document per filtered or
// selected asset, zipped. Entry names keep the asset's path relative to its
// storage-location root, so two assets with the same file name in different
// folders stay distinct.
func (s *Server) handleExportMetadataXMP(ctx context.Context, in *ExportMetadataInput) (*huma.StreamResponse, error) {
	plan, err := s.prepareMetadataExport(ctx, in, "zip")
	if err != nil {
		return nil, err
	}
	return &huma.StreamResponse{Body: func(hctx huma.Context) { //nolint:contextcheck // the stream runs under hctx, not the handler ctx
		clearExportWriteDeadline(hctx)
		hctx.SetHeader("Content-Type", exportZIPContentType)
		hctx.SetHeader("Content-Disposition", `attachment; filename="`+exportFilename("zip")+`"`)
		zw := zip.NewWriter(hctx.BodyWriter())
		used := map[string]bool{}
		err := s.forEachExportPage(hctx.Context(), plan, func(rows []exportRow) error {
			for _, row := range rows {
				name := uniqueExportEntryName(used, row.xmpEntryName())
				entry, err := zw.Create(name)
				if err != nil {
					return err
				}
				if _, err := entry.Write(row.xmpDocument()); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			// Deliberately do not close the archive: zw.Close() writes the
			// central directory for whatever entries did land, which hands
			// the client a structurally valid ZIP holding only part of the
			// library -- a short export indistinguishable from a complete
			// one. Leaving it unterminated makes the truncation surface as
			// a corrupt zip instead.
			s.logExportStreamError("zip", err)
			return
		}
		if cerr := zw.Close(); cerr != nil {
			s.log.Error("metadata export: finalise xmp zip", "err", cerr)
		}
	}}, nil
}

// exportFilename is the Content-Disposition attachment name. The date comes
// from the server clock, so it is the same on every demo run.
func exportFilename(ext string) string {
	return "branchdam-metadata-" + clock.Now().UTC().Format("20060102") + "." + ext
}

// clearExportWriteDeadline opts a streamed export out of the server's
// http.Server.WriteTimeout. That timeout (cmd/branchdam/main.go, 15s by
// default) is a single absolute deadline for the whole response and flushing
// does not extend it, so a full-library export -- which spends more than that
// in SQLite work alone -- would be torn down mid-body with only a short file
// to show for it. Same hazard, same fix as the SSE handler (events.go): clear
// the deadline and let ctx.Done() (the client going away) and s.shutdown (the
// server restarting, see forEachExportPage) bound the stream instead.
// BodyWriter is humago's raw http.ResponseWriter, so it is the connection the
// deadline is set on.
func clearExportWriteDeadline(hctx huma.Context) {
	rw, ok := hctx.BodyWriter().(http.ResponseWriter)
	if !ok {
		// Only an in-process writer that is not a real response; nothing to
		// clear, and no error to report.
		return
	}
	_ = http.NewResponseController(rw).SetWriteDeadline(time.Time{})
}

// exportInterrupted reports whether the server has begun a graceful shutdown.
// A nil s.shutdown (tests that never wire one) never interrupts.
func (s *Server) exportInterrupted() bool {
	select {
	case <-s.shutdown:
		return true
	default:
		return false
	}
}

// logExportStreamError records why a stream stopped after its headers were
// sent. A shutdown is an ordinary event, logged at info; anything else is a
// real failure.
func (s *Server) logExportStreamError(format string, err error) {
	if errors.Is(err, errExportShuttingDown) {
		s.log.Info("metadata export: stopped for shutdown", "format", format)
		return
	}
	s.log.Error("metadata export: stream", "format", format, "err", err)
}

// prepareMetadataExport authorises the request, resolves its selection or
// filters and records the export in the actor audit before any bytes stream.
// The audit row is written up front on purpose: a client that disconnects
// mid-download still leaves the record that it asked for the data.
func (s *Server) prepareMetadataExport(ctx context.Context, in *ExportMetadataInput, format string) (exportPlan, error) {
	actor, err := s.enrichmentActor(ctx)
	if err != nil {
		return exportPlan{}, err
	}
	// A person's export is the on-demand path issue #722 decided on. An
	// assistant (an OAuth MCP session or an mcp:* token) may read assets
	// through MCP, but taking the library's curated metadata out of the DAM
	// is a human action. A paired device cannot reach this route at all
	// (only /api/v1/agent authenticates a machine principal), and this check
	// keeps that true if that ever changes.
	if actor.Source != fields.SourceUser {
		return exportPlan{}, huma.Error403Forbidden("exporting metadata is done by a person")
	}

	plan := exportPlan{locations: map[int64]sqlcgen.StorageLocation{}}
	if strings.TrimSpace(in.IDs) != "" {
		selection, err := parseExportSelection(in.IDs)
		if err != nil {
			return exportPlan{}, err
		}
		// Resolve the selection up front: the audit's asset count must be
		// what actually streams, not how many ids the caller named.
		nodes, err := s.exportSelectionNodes(ctx, selection)
		if err != nil {
			return exportPlan{}, err
		}
		plan.bySelection = true
		plan.selectionNodes = nodes
		plan.total = int64(len(nodes))
	} else {
		// An export covers every matching file, not one row per version stack.
		in.Stack = false
		f, _, err := s.prepareAssetSearch(ctx, &in.ListAssetsInput)
		if err != nil {
			return exportPlan{}, err
		}
		total, err := s.countAssets(ctx, f)
		if err != nil {
			return exportPlan{}, huma.Error500InternalServerError("count export assets", err)
		}
		plan.f = f
		plan.total = total
	}

	locs, err := s.db.Reader.ListStorageLocations(ctx)
	if err != nil {
		return exportPlan{}, huma.Error500InternalServerError("list storage locations", err)
	}
	for _, loc := range locs {
		plan.locations[loc.ID] = loc
	}

	if s.audit != nil {
		details := map[string]any{"format": format, "assets": plan.total}
		if plan.bySelection {
			details["selection"] = true
		}
		if err := s.audit.WriteActorAudit(ctx, principalFromCtx(ctx), audit.EventMetadataExported, "export", format, details); err != nil {
			return exportPlan{}, huma.Error500InternalServerError("write audit", err)
		}
	}
	return plan, nil
}

// parseExportSelection parses the comma-separated ids= param, rejecting
// anything that is not a positive integer and capping the list so one request
// cannot ask for an unbounded lookup.
func parseExportSelection(raw string) ([]int64, error) {
	seen := map[int64]bool{}
	var ids []int64
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		id, err := strconv.ParseInt(part, 10, 64)
		if err != nil || id <= 0 {
			return nil, huma.Error422UnprocessableEntity("ids must be comma-separated positive asset ids")
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
		if len(ids) > maxExportSelection {
			return nil, huma.Error422UnprocessableEntity(fmt.Sprintf("ids names more than %d assets", maxExportSelection))
		}
	}
	if len(ids) == 0 {
		return nil, huma.Error422UnprocessableEntity("ids must name at least one asset")
	}
	return ids, nil
}

// forEachExportPage walks the plan's assets one page at a time, handing fn
// enriched rows in the list's order (newest first unless sort says otherwise).
// Paging rather than buffering the whole result is what keeps the export's
// memory flat for a large library.
//
// Between pages it also watches s.shutdown. Clearing the write deadline above
// is what lets an export run for minutes, and http.Server.Shutdown does not
// cancel in-flight request contexts -- it only waits for connections to go
// idle -- so without this case a full-library export would burn the whole
// shutdown timeout and then have the reader pool closed underneath it
// mid-body. Same hazard, same fix as the SSE handler (events.go).
func (s *Server) forEachExportPage(ctx context.Context, plan exportPlan, fn func([]exportRow) error) error {
	if plan.bySelection {
		for start := 0; start < len(plan.selectionNodes); start += exportPageSize {
			if s.exportInterrupted() {
				return errExportShuttingDown
			}
			end := min(start+exportPageSize, len(plan.selectionNodes))
			rows, err := s.enrichExportRows(ctx, plan.selectionNodes[start:end], plan.locations)
			if err != nil {
				return err
			}
			if err := fn(rows); err != nil {
				return err
			}
		}
		return nil
	}

	for offset := int64(0); ; offset += exportPageSize {
		if s.exportInterrupted() {
			return errExportShuttingDown
		}
		nodes, _, err := s.listAssetPage(ctx, plan.f, exportPageSize, offset)
		if err != nil {
			return err
		}
		if len(nodes) == 0 {
			return nil
		}
		rows, err := s.enrichExportRows(ctx, nodes, plan.locations)
		if err != nil {
			return err
		}
		if err := fn(rows); err != nil {
			return err
		}
		if len(nodes) < exportPageSize {
			return nil
		}
	}
}

// exportSelectionNodes resolves an explicit selection in the order the caller
// named the ids. Rows the asset list would not show are skipped: an archived
// or trashed node, and a superseded version, are not part of the current
// library view. A missing node is exported (its metadata still exists); an id
// that is not in the database at all is skipped.
func (s *Server) exportSelectionNodes(ctx context.Context, ids []int64) ([]sqlcgen.MediaNode, error) {
	nodes := make([]sqlcgen.MediaNode, 0, len(ids))
	for _, id := range ids {
		node, err := s.db.Reader.GetMediaNodeByID(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, huma.Error500InternalServerError("get export asset", err)
		}
		if node.LifecycleState == "ARCHIVED" || node.LifecycleState == "TRASHED" || node.SupersededBy.Valid {
			continue
		}
		if node.StorageLocationID == 0 {
			continue
		}
		nodes = append(nodes, node)
	}
	return nodes, nil
}

// enrichExportRows loads the per-asset metadata of one page: the effective
// asset fields, tags, people, named places, resolved location, capture-time
// offset and master path. One batch query per kind keeps a page of 200 to a
// fixed number of round trips.
func (s *Server) enrichExportRows(ctx context.Context, nodes []sqlcgen.MediaNode, locations map[int64]sqlcgen.StorageLocation) ([]exportRow, error) {
	ids := make([]int64, len(nodes))
	for i, n := range nodes {
		ids[i] = n.ID
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	arg := string(raw)
	q := s.db.Reader

	fieldRows, err := q.ListExportEffectiveFields(ctx, arg)
	if err != nil {
		return nil, huma.Error500InternalServerError("export fields", err)
	}
	tagRows, err := q.ListExportTags(ctx, arg)
	if err != nil {
		return nil, huma.Error500InternalServerError("export tags", err)
	}
	personRows, err := q.ListExportPeople(ctx, arg)
	if err != nil {
		return nil, huma.Error500InternalServerError("export people", err)
	}
	placeRows, err := q.ListExportPlaces(ctx, arg)
	if err != nil {
		return nil, huma.Error500InternalServerError("export places", err)
	}
	locRows, err := q.ListExportLocations(ctx, arg)
	if err != nil {
		return nil, huma.Error500InternalServerError("export locations", err)
	}
	offsetRows, err := q.ListExportCaptureOffsets(ctx, arg)
	if err != nil {
		return nil, huma.Error500InternalServerError("export capture offsets", err)
	}
	masterRows, err := q.ListExportMasterPaths(ctx, arg)
	if err != nil {
		return nil, huma.Error500InternalServerError("export master paths", err)
	}

	fieldValues := make(map[int64]map[string]string, len(nodes))
	for _, row := range fieldRows {
		if fieldValues[row.NodeID] == nil {
			fieldValues[row.NodeID] = map[string]string{}
		}
		fieldValues[row.NodeID][row.Field] = row.Value
	}
	tags := map[int64][]string{}
	for _, row := range tagRows {
		tags[row.NodeID] = append(tags[row.NodeID], row.Tag)
	}
	people := map[int64][]string{}
	for _, row := range personRows {
		people[row.NodeID] = append(people[row.NodeID], row.PersonName)
	}
	places := map[int64][]string{}
	for _, row := range placeRows {
		places[row.NodeID] = append(places[row.NodeID], row.Name)
	}
	geos := make(map[int64]*exportGeo, len(locRows))
	for _, row := range locRows {
		geos[row.NodeID] = &exportGeo{
			lat: row.Lat, lon: row.Lon,
			country: row.Country, admin1: row.Admin1, city: row.City,
		}
	}
	offsets := make(map[int64]string, len(offsetRows))
	for _, row := range offsetRows {
		offsets[row.NodeID] = row.Value
	}
	// The query is ordered depth-first per node; the first row is the nearest
	// Tier-3 ancestor.
	masters := make(map[int64]string, len(masterRows))
	for _, row := range masterRows {
		if _, ok := masters[row.NodeID]; !ok {
			masters[row.NodeID] = row.MasterPath
		}
	}

	rows := make([]exportRow, 0, len(nodes))
	for _, node := range nodes {
		loc := locations[node.StorageLocationID]
		rows = append(rows, exportRow{
			node:          node,
			locationName:  loc.Name,
			rootPath:      loc.RootPath,
			fieldValues:   fieldValues[node.ID],
			tags:          tags[node.ID],
			people:        people[node.ID],
			places:        places[node.ID],
			geo:           geos[node.ID],
			captureOffset: offsets[node.ID],
			masterPath:    masters[node.ID],
		})
	}
	return rows, nil
}

// csvRecord is one row in exportCSVHeader's order.
func (r exportRow) csvRecord() []string {
	utc, local := r.captureTimes()
	camera := ""
	if r.node.CameraModel.Valid {
		camera = r.node.CameraModel.String
	}
	return []string{
		r.node.FilePath,
		r.locationName,
		utc,
		local,
		camera,
		r.fieldValues[fields.Rating],
		r.fieldValues[fields.Label],
		r.fieldValues[fields.Title],
		r.fieldValues[fields.Caption],
		strings.Join(r.tags, ";"),
		strings.Join(r.people, ";"),
		r.place(),
		r.gps(),
		r.masterPath,
	}
}

// captureTimes is the capture time in UTC and, when the file names its zone
// offset, the same instant in that zone. Both empty when the asset has no
// capture time.
func (r exportRow) captureTimes() (utc, local string) {
	if !r.node.CapturedAtUnix.Valid {
		return "", ""
	}
	t := time.Unix(r.node.CapturedAtUnix.Int64, 0).UTC()
	if secs, ok := parseZoneOffset(r.captureOffset); ok {
		local = t.In(time.FixedZone("", secs)).Format(time.RFC3339)
	}
	return t.Format(time.RFC3339), local
}

// place renders the resolved place as "City, Region, Country", with named
// places appended after a "; " so the comma-joined administrative parts stay
// distinguishable from the free-form named places.
func (r exportRow) place() string {
	var parts []string
	if r.geo != nil {
		for _, part := range []string{r.geo.city, r.geo.admin1, r.geo.country} {
			if part != "" {
				parts = append(parts, part)
			}
		}
	}
	out := strings.Join(parts, ", ")
	if len(r.places) > 0 {
		if out != "" {
			out += "; "
		}
		out += strings.Join(r.places, "; ")
	}
	return out
}

// gps renders the effective point as "lat,lon" (six decimals, about 0.1 m).
func (r exportRow) gps() string {
	if r.geo == nil {
		return ""
	}
	return fmt.Sprintf("%.6f,%.6f", r.geo.lat, r.geo.lon)
}

// xmpEntryName is the zip entry the asset's XMP document goes into.
func (r exportRow) xmpEntryName() string {
	return metadata.SidecarFilename(r.rootPath, r.node.FilePath, r.node.FileName)
}

// xmpDocument is the asset's curated metadata as a standalone XMP packet.
// Every value is the effective one: a person's edit outranks the file's own.
func (r exportRow) xmpDocument() []byte {
	sidecar := metadata.Sidecar{
		NodeID:    r.node.ID,
		NodeUUID:  r.node.NodeUuid,
		WrittenAt: clock.Now(),
		Rating:    r.fieldValues[fields.Rating],
		Label:     r.fieldValues[fields.Label],
		Title:     r.fieldValues[fields.Title],
		Caption:   r.fieldValues[fields.Caption],
		Creator:   r.fieldValues[fields.Creator],
		Copyright: r.fieldValues[fields.Copyright],
		Tags:      r.tags,
		People:    r.people,
	}
	if r.geo != nil {
		sidecar.City = r.geo.city
		sidecar.State = r.geo.admin1
		sidecar.Country = r.geo.country
	}
	return sidecar.XMP()
}

// uniqueExportEntryName disambiguates an entry name that another asset
// already took (two storage locations can expose the same relative path).
func uniqueExportEntryName(used map[string]bool, base string) string {
	name := base
	if used[name] {
		name = strconv.FormatInt(int64(len(used)), 10) + "-" + base
	}
	for used[name] {
		name = "x-" + name
	}
	used[name] = true
	return name
}

// parseZoneOffset reads an EXIF zone offset ("+02:00", "-0500", "+02") and
// returns it in seconds.
func parseZoneOffset(value string) (int, bool) {
	value = strings.TrimSpace(value)
	if len(value) < 3 {
		return 0, false
	}
	sign := 1
	switch value[0] {
	case '+':
	case '-':
		sign = -1
	default:
		return 0, false
	}
	rest := value[1:]
	hours, minutes := 0, 0
	if h, m, ok := strings.Cut(rest, ":"); ok {
		var err error
		if hours, err = strconv.Atoi(h); err != nil {
			return 0, false
		}
		if minutes, err = strconv.Atoi(m); err != nil {
			return 0, false
		}
	} else if len(rest) == 4 {
		var err error
		if hours, err = strconv.Atoi(rest[:2]); err != nil {
			return 0, false
		}
		if minutes, err = strconv.Atoi(rest[2:]); err != nil {
			return 0, false
		}
	} else if len(rest) == 2 {
		var err error
		if hours, err = strconv.Atoi(rest); err != nil {
			return 0, false
		}
	} else {
		return 0, false
	}
	if hours > 14 || minutes > 59 {
		return 0, false
	}
	return sign * (hours*3600 + minutes*60), true
}
