package ippserver

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/OpenPrinting/goipp"

	"relayprint/services/agent/internal/model"
	"relayprint/services/agent/internal/platform"
	"relayprint/services/agent/internal/store"
)

type mockSystem struct {
	printed chan []byte
	tickets chan model.PrintTicket
}

func (m *mockSystem) ListPrinters(string) ([]model.Printer, error)           { return nil, nil }
func (m *mockSystem) InstallRemote(string, string) (string, error)           { return "RelayPrint_Test", nil }
func (m *mockSystem) ReconfigureRemote(string, string, string, string) error { return nil }
func (m *mockSystem) RemoveRemote(string) error                              { return nil }
func (m *mockSystem) IsInstalled(string) (bool, error)                       { return true, nil }
func (m *mockSystem) OpenPrinterSettings() error                             { return nil }
func (m *mockSystem) Cancel(string, string) error                            { return nil }
func (m *mockSystem) JobStatus(string, string) (platform.JobState, error) {
	return platform.JobState{Status: "completed"}, nil
}
func (m *mockSystem) Print(_ string, path string, _ int, ticket model.PrintTicket) (string, error) {
	data, err := os.ReadFile(path)
	if err == nil {
		m.printed <- data
		if m.tickets != nil {
			m.tickets <- ticket
		}
	}
	return "native-test", err
}

type testIPP struct {
	handler      http.Handler
	store        *store.Store
	self         model.SelfDevice
	printer      model.Printer
	token        string
	printData    chan []byte
	printTickets chan model.PrintTicket
}

func setupIPP(t *testing.T) testIPP {
	t.Helper()
	dataStore, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = dataStore.Close() })
	self, err := dataStore.EnsureSelf("Alex", "TEST-HOST-01")
	if err != nil {
		t.Fatal(err)
	}
	printer := model.Printer{
		ID: store.StablePrinterID(self.ID, "Canon_G3010"), SystemName: "Canon_G3010", DisplayName: "Canon G3010", Status: "ready",
		Capabilities: []string{"Color", "A4", "Duplex"},
		PrintProfile: model.PrinterPrintProfile{
			Media: []model.MediaSize{
				{Name: "iso_a4_210x297mm", WidthMicrons: 210000, HeightMicrons: 297000},
				{Name: "om_100x150mm_100x150mm", WidthMicrons: 100000, HeightMicrons: 150000},
			},
			DefaultMedia: "iso_a4_210x297mm", ColorModes: []string{"monochrome", "color"}, DefaultColorMode: "color",
			Sides: []string{"one-sided", "two-sided-long-edge", "two-sided-short-edge"}, DefaultSides: "one-sided",
			ResolutionsDPI: []int{203, 300}, DefaultResolutionDPI: 300,
		},
	}
	if err := dataStore.ReplaceLocalPrinters(self, []model.Printer{printer}); err != nil {
		t.Fatal(err)
	}
	if err := dataStore.SetPrinterShared(printer.ID, true); err != nil {
		t.Fatal(err)
	}
	token, err := dataStore.EnsurePrinterGrant(printer.ID, self.ID)
	if err != nil {
		t.Fatal(err)
	}
	printData := make(chan []byte, 1)
	printTickets := make(chan model.PrintTicket, 1)
	server, err := New(dataStore, &mockSystem{printed: printData, tickets: printTickets}, self, filepath.Join(t.TempDir(), "spool"))
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("POST /ipp/{printerID}/{token}", server)
	return testIPP{handler: mux, store: dataStore, self: self, printer: printer, token: token, printData: printData, printTickets: printTickets}
}

func TestGetPrinterAttributes(t *testing.T) {
	fixture := setupIPP(t)
	request := goipp.NewRequest(goipp.DefaultVersion, goipp.OpGetPrinterAttributes, 42)
	request.Operation.Add(goipp.MakeAttr("attributes-charset", goipp.TagCharset, goipp.String("utf-8")))
	request.Operation.Add(goipp.MakeAttr("attributes-natural-language", goipp.TagLanguage, goipp.String("en")))
	request.Operation.Add(goipp.MakeAttr("requested-attributes", goipp.TagKeyword, goipp.String("all")))
	payload, err := request.EncodeBytes()
	if err != nil {
		t.Fatal(err)
	}
	httpRequest := httptest.NewRequest(http.MethodPost, "/ipp/"+fixture.printer.ID+"/"+fixture.token, bytes.NewReader(payload))
	httpRequest.Header.Set("Content-Type", goipp.ContentType)
	httpRequest.Host = "relayprint.local:53843"
	recorder := httptest.NewRecorder()
	fixture.handler.ServeHTTP(recorder, httpRequest)
	if recorder.Code != http.StatusOK {
		t.Fatalf("unexpected HTTP status: %d %s", recorder.Code, recorder.Body.String())
	}
	response := &goipp.Message{}
	if err := response.Decode(recorder.Body); err != nil {
		t.Fatal(err)
	}
	if goipp.Status(response.Code) != goipp.StatusOk {
		t.Fatalf("unexpected IPP status: %s", goipp.Status(response.Code))
	}
	if got := attrString(response.Printer, "printer-name", ""); got != fixture.printer.DisplayName {
		t.Fatalf("unexpected printer-name: %q", got)
	}
	if got := attrString(response.Printer, "printer-info", ""); got != fixture.printer.DisplayName || strings.Contains(got, "Shared by") {
		t.Fatalf("printer-info must be concise and printer-specific: %q", got)
	}
	if got := attrString(response.Printer, "printer-make-and-model", ""); got != fixture.printer.DisplayName || strings.Contains(got, "via RelayPrint") {
		t.Fatalf("printer model must not contain a generic RelayPrint suffix: %q", got)
	}
	if got := attrString(response.Printer, "printer-uri-supported", ""); got == "" {
		t.Fatal("printer-uri-supported is missing")
	}
	if attrBoolean(response.Printer, "page-ranges-supported", true) {
		t.Fatal("RelayPrint advertised page ranges that are not forwarded to the host driver")
	}
	if got := attrString(response.Printer, "sides-supported", ""); got != "one-sided" {
		t.Fatalf("RelayPrint advertised an unsupported duplex mode: %q", got)
	}
}

func TestWriteResponseDoesNotReturnPartialIPPWhenEncodingFails(t *testing.T) {
	response := goipp.NewResponse(goipp.DefaultVersion, goipp.StatusOk, 91)
	response.Operation = goipp.Attributes{
		goipp.MakeAttr("attributes-charset", goipp.TagCharset, goipp.String("utf-8")),
	}
	response.Printer = goipp.Attributes{
		goipp.MakeAttr("broken-integer", goipp.TagInteger, goipp.String("not-an-integer")),
	}
	recorder := httptest.NewRecorder()
	(&Server{}).writeResponse(recorder, response)
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("encoding failure returned status %d with a partial IPP body", recorder.Code)
	}
	if strings.EqualFold(recorder.Header().Get("Content-Type"), goipp.ContentType) {
		t.Fatal("encoding failure was mislabeled as a valid IPP response")
	}
}

func TestValidateJobRejectsOptionsThatCannotReachHostDriver(t *testing.T) {
	fixture := setupIPP(t)
	request := goipp.NewRequest(goipp.DefaultVersion, goipp.OpValidateJob, 43)
	request.Operation.Add(goipp.MakeAttr("attributes-charset", goipp.TagCharset, goipp.String("utf-8")))
	request.Operation.Add(goipp.MakeAttr("attributes-natural-language", goipp.TagLanguage, goipp.String("en")))
	request.Operation.Add(goipp.MakeAttr("document-format", goipp.TagMimeType, goipp.String("application/pdf")))
	request.Job.Add(goipp.MakeAttr("page-ranges", goipp.TagRange, goipp.Range{Lower: 1, Upper: 1}))
	payload, err := request.EncodeBytes()
	if err != nil {
		t.Fatal(err)
	}
	httpRequest := httptest.NewRequest(http.MethodPost, "/ipp/"+fixture.printer.ID+"/"+fixture.token, bytes.NewReader(payload))
	httpRequest.Header.Set("Content-Type", goipp.ContentType)
	httpRequest.Host = "relayprint.local:53843"
	recorder := httptest.NewRecorder()
	fixture.handler.ServeHTTP(recorder, httpRequest)
	response := &goipp.Message{}
	if err := response.Decode(recorder.Body); err != nil {
		t.Fatal(err)
	}
	if goipp.Status(response.Code) != goipp.StatusErrorAttributesOrValues {
		t.Fatalf("unsupported page range was accepted: %s", goipp.Status(response.Code))
	}
}

func TestCompactPrinterTextUsesUnicodeLengthLimit(t *testing.T) {
	got := compactPrinterText(strings.Repeat("打印", 40), 12)
	if len([]rune(got)) > 12 || !strings.HasSuffix(got, "…") {
		t.Fatalf("printer label was not compacted safely: %q", got)
	}
}

func TestDocumentFormatsForWindowsOnlyAdvertisesPDF(t *testing.T) {
	formats := documentFormatsForOS("windows")
	if len(formats) != 1 || formats[0] != "application/pdf" {
		t.Fatalf("unexpected Windows document formats: %v", formats)
	}
}

func TestDocumentFormatsForUnixIncludePDFAndRaster(t *testing.T) {
	formats := documentFormatsForOS("darwin")
	want := map[string]bool{"application/pdf": false, "image/pwg-raster": false}
	for _, format := range formats {
		if _, ok := want[format]; ok {
			want[format] = true
		}
	}
	for format, found := range want {
		if !found {
			t.Fatalf("document format %q is missing from %v", format, formats)
		}
	}
}

func TestPrinterDescriptionFiltersJobTemplateAttributes(t *testing.T) {
	fixture := setupIPP(t)
	request := goipp.NewRequest(goipp.DefaultVersion, goipp.OpGetPrinterAttributes, 45)
	request.Operation.Add(goipp.MakeAttr("attributes-charset", goipp.TagCharset, goipp.String("utf-8")))
	request.Operation.Add(goipp.MakeAttr("attributes-natural-language", goipp.TagLanguage, goipp.String("en")))
	request.Operation.Add(goipp.MakeAttr("requested-attributes", goipp.TagKeyword, goipp.String("printer-description")))
	payload, err := request.EncodeBytes()
	if err != nil {
		t.Fatal(err)
	}
	httpRequest := httptest.NewRequest(http.MethodPost, "/ipp/"+fixture.printer.ID+"/"+fixture.token, bytes.NewReader(payload))
	httpRequest.Header.Set("Content-Type", goipp.ContentType)
	httpRequest.Host = "relayprint.local:53843"
	recorder := httptest.NewRecorder()
	fixture.handler.ServeHTTP(recorder, httpRequest)
	response := &goipp.Message{}
	if err := response.Decode(recorder.Body); err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"copies-default", "copies-supported", "media-col-database"} {
		if got := attrString(response.Printer, forbidden, ""); got != "" {
			t.Fatalf("%s must be filtered, got %q", forbidden, got)
		}
	}
	if got := attrString(response.Printer, "ipp-features-supported", ""); got != "ipp-everywhere" {
		t.Fatalf("missing IPP Everywhere marker: %q", got)
	}
}

func TestCreateJobThenSendDocument(t *testing.T) {
	fixture := setupIPP(t)
	create := goipp.NewRequest(goipp.DefaultVersion, goipp.OpCreateJob, 46)
	create.Operation.Add(goipp.MakeAttr("attributes-charset", goipp.TagCharset, goipp.String("utf-8")))
	create.Operation.Add(goipp.MakeAttr("attributes-natural-language", goipp.TagLanguage, goipp.String("en")))
	create.Operation.Add(goipp.MakeAttr("requesting-user-name", goipp.TagName, goipp.String("Alex")))
	create.Operation.Add(goipp.MakeAttr("job-name", goipp.TagName, goipp.String("reliable-job.pdf")))
	createPayload, err := create.EncodeBytes()
	if err != nil {
		t.Fatal(err)
	}
	createRequest := httptest.NewRequest(http.MethodPost, "/ipp/"+fixture.printer.ID+"/"+fixture.token, bytes.NewReader(createPayload))
	createRequest.Header.Set("Content-Type", goipp.ContentType)
	createRequest.Host = "relayprint.local:53843"
	createRecorder := httptest.NewRecorder()
	fixture.handler.ServeHTTP(createRecorder, createRequest)
	createResponse := &goipp.Message{}
	if err := createResponse.Decode(createRecorder.Body); err != nil {
		t.Fatal(err)
	}
	jobID := attrInteger(createResponse.Job, "job-id", 0)
	if jobID < 1 {
		t.Fatalf("invalid job-id: %d", jobID)
	}

	send := goipp.NewRequest(goipp.DefaultVersion, goipp.OpSendDocument, 47)
	send.Operation.Add(goipp.MakeAttr("attributes-charset", goipp.TagCharset, goipp.String("utf-8")))
	send.Operation.Add(goipp.MakeAttr("attributes-natural-language", goipp.TagLanguage, goipp.String("en")))
	send.Operation.Add(goipp.MakeAttr("requesting-user-name", goipp.TagName, goipp.String("Alex")))
	send.Operation.Add(goipp.MakeAttr("job-id", goipp.TagInteger, goipp.Integer(jobID)))
	send.Operation.Add(goipp.MakeAttr("document-format", goipp.TagMimeType, goipp.String("application/pdf")))
	send.Operation.Add(goipp.MakeAttr("last-document", goipp.TagBoolean, goipp.Boolean(true)))
	sendPayload, err := send.EncodeBytes()
	if err != nil {
		t.Fatal(err)
	}
	document := []byte("%PDF-1.4\n% Reliable RelayPrint test\n%%EOF\n")
	sendRequest := httptest.NewRequest(http.MethodPost, "/ipp/"+fixture.printer.ID+"/"+fixture.token, io.MultiReader(bytes.NewReader(sendPayload), bytes.NewReader(document)))
	sendRequest.Header.Set("Content-Type", goipp.ContentType)
	sendRequest.Host = "relayprint.local:53843"
	sendRecorder := httptest.NewRecorder()
	fixture.handler.ServeHTTP(sendRecorder, sendRequest)
	sendResponse := &goipp.Message{}
	if err := sendResponse.Decode(sendRecorder.Body); err != nil {
		t.Fatal(err)
	}
	if goipp.Status(sendResponse.Code) != goipp.StatusOk {
		t.Fatalf("unexpected Send-Document status: %s", goipp.Status(sendResponse.Code))
	}
	select {
	case printed := <-fixture.printData:
		if !bytes.Equal(printed, document) {
			t.Fatalf("spooled document changed: %q", printed)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("print adapter was not called")
	}
}

func TestPrintJobSpoolsAndTracksDocument(t *testing.T) {
	fixture := setupIPP(t)
	request := goipp.NewRequest(goipp.DefaultVersion, goipp.OpPrintJob, 43)
	request.Operation.Add(goipp.MakeAttr("attributes-charset", goipp.TagCharset, goipp.String("utf-8")))
	request.Operation.Add(goipp.MakeAttr("attributes-natural-language", goipp.TagLanguage, goipp.String("en")))
	request.Operation.Add(goipp.MakeAttr("requesting-user-name", goipp.TagName, goipp.String("Alex")))
	request.Operation.Add(goipp.MakeAttr("job-name", goipp.TagName, goipp.String("invoice.pdf")))
	request.Operation.Add(goipp.MakeAttr("document-format", goipp.TagMimeType, goipp.String("application/pdf")))
	request.Job.Add(goipp.MakeAttrCollection("media-col",
		goipp.MakeAttr("media-size-name", goipp.TagKeyword, goipp.String("om_100x150mm_100x150mm")),
		goipp.MakeAttrCollection("media-size",
			goipp.MakeAttr("x-dimension", goipp.TagInteger, goipp.Integer(10000)),
			goipp.MakeAttr("y-dimension", goipp.TagInteger, goipp.Integer(15000)),
		),
	))
	request.Job.Add(goipp.MakeAttr("orientation-requested", goipp.TagEnum, goipp.Integer(4)))
	request.Job.Add(goipp.MakeAttr("sides", goipp.TagKeyword, goipp.String("two-sided-long-edge")))
	request.Job.Add(goipp.MakeAttr("print-color-mode", goipp.TagKeyword, goipp.String("monochrome")))
	request.Job.Add(goipp.MakeAttr("printer-resolution", goipp.TagResolution, goipp.Resolution{Xres: 300, Yres: 300, Units: goipp.UnitsDpi}))
	payload, err := request.EncodeBytes()
	if err != nil {
		t.Fatal(err)
	}
	document := []byte("%PDF-1.4\n% RelayPrint test\n%%EOF\n")
	httpRequest := httptest.NewRequest(http.MethodPost, "/ipp/"+fixture.printer.ID+"/"+fixture.token, io.MultiReader(bytes.NewReader(payload), bytes.NewReader(document)))
	httpRequest.Header.Set("Content-Type", goipp.ContentType)
	httpRequest.Host = "relayprint.local:53843"
	recorder := httptest.NewRecorder()
	fixture.handler.ServeHTTP(recorder, httpRequest)
	response := &goipp.Message{}
	if err := response.Decode(recorder.Body); err != nil {
		t.Fatal(err)
	}
	if goipp.Status(response.Code) != goipp.StatusOk {
		t.Fatalf("unexpected IPP status: %s", goipp.Status(response.Code))
	}
	select {
	case printed := <-fixture.printData:
		if !bytes.Equal(printed, document) {
			t.Fatalf("spooled document changed: %q", printed)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("print adapter was not called")
	}
	select {
	case ticket := <-fixture.printTickets:
		if ticket.MediaName != "om_100x150mm_100x150mm" || ticket.WidthMicrons != 100000 || ticket.HeightMicrons != 150000 || ticket.Orientation != 4 || ticket.Sides != "two-sided-long-edge" || ticket.ColorMode != "monochrome" || ticket.ResolutionDPI != 300 {
			t.Fatalf("print ticket was not preserved: %#v", ticket)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("print ticket was not forwarded")
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		state, err := fixture.store.State(fixture.self)
		if err != nil {
			t.Fatal(err)
		}
		if len(state.Jobs) == 1 && state.Jobs[0].Status == "completed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("job did not complete: %#v", state.Jobs)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRejectsInvalidGrant(t *testing.T) {
	fixture := setupIPP(t)
	request := goipp.NewRequest(goipp.DefaultVersion, goipp.OpGetPrinterAttributes, 44)
	payload, _ := request.EncodeBytes()
	httpRequest := httptest.NewRequest(http.MethodPost, "/ipp/"+fixture.printer.ID+"/invalid", bytes.NewReader(payload))
	httpRequest.Header.Set("Content-Type", goipp.ContentType)
	recorder := httptest.NewRecorder()
	fixture.handler.ServeHTTP(recorder, httpRequest)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", recorder.Code)
	}
}

func TestRejectsOversizedIPPAttributeSection(t *testing.T) {
	fixture := setupIPP(t)
	request := goipp.NewRequest(goipp.DefaultVersion, goipp.OpGetPrinterAttributes, 72)
	request.Operation.Add(goipp.MakeAttr("attributes-charset", goipp.TagCharset, goipp.String("utf-8")))
	request.Operation.Add(goipp.MakeAttr("attributes-natural-language", goipp.TagLanguage, goipp.String("en")))
	largeValue := strings.Repeat("a", 32000)
	for index := 0; index < 34; index++ {
		request.Operation.Add(goipp.MakeAttr("oversized", goipp.TagText, goipp.String(largeValue)))
	}
	payload, err := request.EncodeBytes()
	if err != nil {
		t.Fatal(err)
	}
	if len(payload) <= maxIPPAttributeSize {
		t.Fatalf("test payload is only %d bytes", len(payload))
	}
	httpRequest := httptest.NewRequest(http.MethodPost, "/ipp/"+fixture.printer.ID+"/"+fixture.token, bytes.NewReader(payload))
	httpRequest.Header.Set("Content-Type", goipp.ContentType)
	recorder := httptest.NewRecorder()
	fixture.handler.ServeHTTP(recorder, httpRequest)
	if recorder.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized IPP attributes returned %d: %s", recorder.Code, recorder.Body.String())
	}
}

func TestDeviceCannotCancelAnotherDevicesJob(t *testing.T) {
	fixture := setupIPP(t)
	for _, device := range []model.Device{
		{ID: "device_a", OwnerName: "A", Hostname: "A-PC", Status: "online", Access: "discovered", LastSeen: time.Now().UTC().Format(time.RFC3339)},
		{ID: "device_b", OwnerName: "B", Hostname: "B-PC", Status: "online", Access: "discovered", LastSeen: time.Now().UTC().Format(time.RFC3339)},
	} {
		if err := fixture.store.UpsertDevice(device); err != nil {
			t.Fatal(err)
		}
		if err := fixture.store.CompleteDevicePairing(device.ID); err != nil {
			t.Fatal(err)
		}
	}
	tokenB, err := fixture.store.EnsurePrinterGrant(fixture.printer.ID, "device_b")
	if err != nil {
		t.Fatal(err)
	}
	job := model.Job{ID: "job_owned_by_a", PrinterID: fixture.printer.ID, PrinterName: fixture.printer.DisplayName, OwnerDeviceID: "device_a", OwnerName: "A", DocumentName: "private.pdf", Status: "queued"}
	if err := fixture.store.CreateJob(job); err != nil {
		t.Fatal(err)
	}
	ippJobID, err := fixture.store.CreateIPPJob(job.ID, fixture.printer.ID)
	if err != nil {
		t.Fatal(err)
	}

	request := goipp.NewRequest(goipp.DefaultVersion, goipp.OpCancelJob, 71)
	request.Operation.Add(goipp.MakeAttr("attributes-charset", goipp.TagCharset, goipp.String("utf-8")))
	request.Operation.Add(goipp.MakeAttr("attributes-natural-language", goipp.TagLanguage, goipp.String("en")))
	request.Operation.Add(goipp.MakeAttr("job-id", goipp.TagInteger, goipp.Integer(ippJobID)))
	payload, err := request.EncodeBytes()
	if err != nil {
		t.Fatal(err)
	}
	httpRequest := httptest.NewRequest(http.MethodPost, "/ipp/"+fixture.printer.ID+"/"+tokenB, bytes.NewReader(payload))
	httpRequest.Header.Set("Content-Type", goipp.ContentType)
	recorder := httptest.NewRecorder()
	fixture.handler.ServeHTTP(recorder, httpRequest)
	response := &goipp.Message{}
	if err := response.Decode(recorder.Body); err != nil {
		t.Fatal(err)
	}
	if goipp.Status(response.Code) != goipp.StatusErrorNotFound {
		t.Fatalf("cross-device cancellation was not rejected: %s", goipp.Status(response.Code))
	}
	stored, err := fixture.store.Job(job.ID)
	if err != nil || stored.Status != "queued" {
		t.Fatalf("another device changed the job: %#v %v", stored, err)
	}
}
