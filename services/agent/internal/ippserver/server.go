package ippserver

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/OpenPrinting/goipp"

	"relayprint/services/agent/internal/identity"
	"relayprint/services/agent/internal/model"
	"relayprint/services/agent/internal/platform"
	"relayprint/services/agent/internal/printqueue"
	"relayprint/services/agent/internal/store"
)

const maxDocumentSize = 100 * 1024 * 1024
const maxSpoolSize = 512 * 1024 * 1024
const maxActiveJobsPerDevice = 10
const maxIPPAttributeSize = 1 * 1024 * 1024
const maxIPPRequestSize = maxIPPAttributeSize + maxDocumentSize + 1

type Server struct {
	store    *store.Store
	system   platform.System
	self     model.SelfDevice
	spoolDir string
	started  time.Time
	queue    *printqueue.Manager
	spoolMu  sync.Mutex
}

func New(dataStore *store.Store, system platform.System, self model.SelfDevice, spoolDir string) (*Server, error) {
	if err := os.MkdirAll(spoolDir, 0o700); err != nil {
		return nil, fmt.Errorf("create IPP spool directory: %w", err)
	}
	return &Server{store: dataStore, system: system, self: self, spoolDir: spoolDir, started: time.Now(), queue: printqueue.New(dataStore, system, spoolDir)}, nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "IPP requires POST", http.StatusMethodNotAllowed)
		return
	}
	if mediaType := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("Content-Type"), ";")[0])); mediaType != goipp.ContentType {
		http.Error(w, "Content-Type must be application/ipp", http.StatusUnsupportedMediaType)
		return
	}
	if r.ContentLength > maxIPPRequestSize {
		http.Error(w, "IPP request is too large", http.StatusRequestEntityTooLarge)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxIPPRequestSize)
	printerID := r.PathValue("printerID")
	token := r.PathValue("token")
	deviceID, err := s.store.ValidatePrinterGrant(printerID, token)
	if err != nil {
		log.Printf("event=ipp_rejected printer_id=%s reason=invalid_grant", printerID)
		http.Error(w, "invalid or revoked printer grant", http.StatusForbidden)
		return
	}
	printer, err := s.store.Printer(printerID)
	if err != nil || printer.Source != "local" || !printer.Shared {
		http.Error(w, "shared printer not found", http.StatusNotFound)
		return
	}

	request := &goipp.Message{}
	attributes := &io.LimitedReader{R: r.Body, N: maxIPPAttributeSize + 1}
	decodeErr := request.Decode(attributes)
	if attributes.N == 0 {
		log.Printf("event=ipp_rejected printer_id=%s device_id=%s reason=attributes_too_large", printerID, deviceID)
		http.Error(w, "IPP attributes are too large", http.StatusRequestEntityTooLarge)
		return
	}
	if decodeErr != nil {
		log.Printf("event=ipp_rejected printer_id=%s device_id=%s reason=invalid_request", printerID, deviceID)
		http.Error(w, "invalid IPP request", http.StatusBadRequest)
		return
	}
	if request.Version.Major() < 1 || request.Version.Major() > 2 {
		s.writeResponse(w, baseResponse(request, goipp.StatusErrorVersionNotSupported, "IPP version is not supported"))
		return
	}
	operation := goipp.Op(request.Code)
	if shouldLogIPPOperation(operation) {
		log.Printf("event=ipp_request operation=%v printer_id=%s device_id=%s", operation, printerID, deviceID)
	}

	printerScheme := "ipp"
	if r.TLS != nil {
		printerScheme = "ipps"
	}
	printerURI := printerScheme + "://" + r.Host + r.URL.Path
	var response *goipp.Message
	switch operation {
	case goipp.OpGetPrinterAttributes, goipp.OpGetPrinterSupportedValues:
		response = s.getPrinterAttributes(request, printer, printerURI)
	case goipp.OpValidateJob:
		response = s.validateJob(request, printer)
	case goipp.OpPrintJob:
		response = s.printJob(request, r.Body, printer, deviceID, token, printerURI)
	case goipp.OpCreateJob:
		response = s.createJob(request, printer, deviceID, token, printerURI)
	case goipp.OpSendDocument:
		response = s.sendDocument(request, r.Body, printer, deviceID, token, printerURI)
	case goipp.OpGetJobs:
		response = s.getJobs(request, printer, deviceID, printerURI)
	case goipp.OpGetJobAttributes:
		response = s.getJobAttributes(request, deviceID, printerURI)
	case goipp.OpCancelJob:
		response = s.cancelJob(request, deviceID)
	case goipp.OpCancelMyJobs:
		response = s.cancelMyJobs(request, printer, deviceID)
	case goipp.OpCloseJob:
		response = s.closeJob(request, deviceID)
	case goipp.OpIdentifyPrinter:
		response = baseResponse(request, goipp.StatusOk, "successful-ok")
	default:
		response = baseResponse(request, goipp.StatusErrorOperationNotSupported, "IPP operation is not supported")
	}
	s.writeResponse(w, response)
}

func shouldLogIPPOperation(operation goipp.Op) bool {
	switch operation {
	case goipp.OpGetPrinterAttributes, goipp.OpGetPrinterSupportedValues, goipp.OpGetJobs, goipp.OpGetJobAttributes:
		return false
	default:
		return true
	}
}

func (s *Server) getPrinterAttributes(request *goipp.Message, printer model.Printer, printerURI string) *goipp.Message {
	response := baseResponse(request, goipp.StatusOk, "successful-ok")
	state := 3
	reasons := "none"
	if printer.Status == "busy" {
		state = 4
	} else if printer.Status == "offline" || printer.Status == "paused" {
		state = 5
		reasons = "offline"
	}
	queueCount := 0
	if current, err := s.store.State(s.self); err == nil {
		for _, job := range current.Jobs {
			if job.PrinterID == printer.ID && isActiveIPPJob(job.Status) {
				queueCount++
			}
		}
	}
	profile := normalizedPrinterProfile(printer)
	operations := []goipp.Value{
		goipp.Integer(goipp.OpPrintJob), goipp.Integer(goipp.OpValidateJob), goipp.Integer(goipp.OpCreateJob),
		goipp.Integer(goipp.OpSendDocument), goipp.Integer(goipp.OpCancelJob), goipp.Integer(goipp.OpGetJobAttributes),
		goipp.Integer(goipp.OpGetJobs), goipp.Integer(goipp.OpGetPrinterAttributes), goipp.Integer(goipp.OpCancelMyJobs),
		goipp.Integer(goipp.OpCloseJob), goipp.Integer(goipp.OpIdentifyPrinter),
	}
	documentFormats := documentFormatsForOS(runtime.GOOS)
	formats := make([]goipp.Value, 0, len(documentFormats))
	for _, format := range documentFormats {
		formats = append(formats, goipp.String(format))
	}
	colorModes := stringValues(profile.ColorModes)
	sides := stringValues(profile.Sides)
	mediaValues := make([]goipp.Value, 0, len(profile.Media))
	mediaCollections := make([]goipp.Value, 0, len(profile.Media))
	mediaSizeCollections := make([]goipp.Value, 0, len(profile.Media))
	for _, media := range profile.Media {
		mediaValues = append(mediaValues, goipp.String(media.Name))
		mediaCollections = append(mediaCollections, goipp.Collection(mediaCollectionAttributes(media)))
		mediaSizeCollections = append(mediaSizeCollections, goipp.Collection(mediaSizeAttributes(media)))
	}
	resolutionValues := make([]goipp.Value, 0, len(profile.ResolutionsDPI))
	for _, dpi := range profile.ResolutionsDPI {
		resolutionValues = append(resolutionValues, goipp.Resolution{Xres: dpi, Yres: dpi, Units: goipp.UnitsDpi})
	}
	defaultMedia := profileMedia(profile, profile.DefaultMedia)

	displayName := compactPrinterText(printer.DisplayName, 63)
	location := compactPrinterText(strings.Trim(strings.TrimSpace(s.self.OwnerName)+" · "+strings.TrimSpace(s.self.Hostname), " ·"), 63)
	uriSecurity := "none"
	webScheme := "http://"
	if strings.HasPrefix(printerURI, "ipps://") {
		uriSecurity = "tls"
		webScheme = "https://"
	}
	webURI := webScheme + strings.TrimPrefix(strings.TrimPrefix(printerURI, "ipp://"), "ipps://")
	attrs := []goipp.Attribute{
		goipp.MakeAttr("printer-uri-supported", goipp.TagURI, goipp.String(printerURI)),
		goipp.MakeAttr("uri-authentication-supported", goipp.TagKeyword, goipp.String("none")),
		goipp.MakeAttr("uri-security-supported", goipp.TagKeyword, goipp.String(uriSecurity)),
		goipp.MakeAttr("printer-name", goipp.TagName, goipp.String(displayName)),
		goipp.MakeAttr("printer-info", goipp.TagText, goipp.String(displayName)),
		goipp.MakeAttr("printer-more-info", goipp.TagURI, goipp.String(webURI)),
		goipp.MakeAttr("printer-location", goipp.TagText, goipp.String(location)),
		goipp.MakeAttr("printer-make-and-model", goipp.TagText, goipp.String(displayName)),
		goipp.MakeAttr("printer-state", goipp.TagEnum, goipp.Integer(state)),
		goipp.MakeAttr("printer-state-reasons", goipp.TagKeyword, goipp.String(reasons)),
		goipp.MakeAttr("printer-is-accepting-jobs", goipp.TagBoolean, goipp.Boolean(printer.Status != "offline" && printer.Status != "paused")),
		goipp.MakeAttr("queued-job-count", goipp.TagInteger, goipp.Integer(queueCount)),
		goipp.MakeAttr("printer-up-time", goipp.TagInteger, goipp.Integer(int(time.Since(s.started).Seconds()))),
		goipp.MakeAttr("printer-current-time", goipp.TagDateTime, goipp.Time{Time: time.Now()}),
		goipp.MakeAttr("ipp-versions-supported", goipp.TagKeyword, goipp.String("1.1"), goipp.String("2.0")),
		goipp.MakeAttr("ipp-features-supported", goipp.TagKeyword, goipp.String("ipp-everywhere")),
		goipp.MakeAttr("operations-supported", goipp.TagEnum, operations[0], operations[1:]...),
		goipp.MakeAttr("charset-configured", goipp.TagCharset, goipp.String("utf-8")),
		goipp.MakeAttr("charset-supported", goipp.TagCharset, goipp.String("utf-8")),
		goipp.MakeAttr("natural-language-configured", goipp.TagLanguage, goipp.String("en")),
		goipp.MakeAttr("generated-natural-language-supported", goipp.TagLanguage, goipp.String("en")),
		goipp.MakeAttr("document-format-default", goipp.TagMimeType, goipp.String("application/pdf")),
		goipp.MakeAttr("document-format-supported", goipp.TagMimeType, formats[0], formats[1:]...),
		goipp.MakeAttr("compression-supported", goipp.TagKeyword, goipp.String("none")),
		goipp.MakeAttr("pdl-override-supported", goipp.TagKeyword, goipp.String("not-attempted")),
		goipp.MakeAttr("multiple-document-jobs-supported", goipp.TagBoolean, goipp.Boolean(false)),
		goipp.MakeAttr("job-ids-supported", goipp.TagBoolean, goipp.Boolean(true)),
		goipp.MakeAttr("preferred-attributes-supported", goipp.TagBoolean, goipp.Boolean(false)),
		goipp.MakeAttr("multiple-operation-time-out", goipp.TagInteger, goipp.Integer(60)),
		goipp.MakeAttr("multiple-operation-time-out-action", goipp.TagKeyword, goipp.String("abort-job")),
		goipp.MakeAttr("page-ranges-supported", goipp.TagBoolean, goipp.Boolean(false)),
		goipp.MakeAttr("color-supported", goipp.TagBoolean, goipp.Boolean(containsString(profile.ColorModes, "color"))),
		goipp.MakeAttr("copies-default", goipp.TagInteger, goipp.Integer(1)),
		goipp.MakeAttr("copies-supported", goipp.TagRange, goipp.Range{Lower: 1, Upper: maxSupportedCopies()}),
		goipp.MakeAttr("media-default", goipp.TagKeyword, goipp.String(defaultMedia.Name)),
		goipp.MakeAttr("media-supported", goipp.TagKeyword, mediaValues[0], mediaValues[1:]...),
		goipp.MakeAttr("media-ready", goipp.TagKeyword, goipp.String(defaultMedia.Name)),
		goipp.MakeAttr("media-col-default", goipp.TagBeginCollection, goipp.Collection(mediaCollectionAttributes(defaultMedia))),
		goipp.MakeAttr("media-col-database", goipp.TagBeginCollection, mediaCollections[0], mediaCollections[1:]...),
		goipp.MakeAttr("media-col-ready", goipp.TagBeginCollection, goipp.Collection(mediaCollectionAttributes(defaultMedia))),
		goipp.MakeAttr("media-bottom-margin-supported", goipp.TagInteger, goipp.Integer(0)),
		goipp.MakeAttr("media-left-margin-supported", goipp.TagInteger, goipp.Integer(0)),
		goipp.MakeAttr("media-right-margin-supported", goipp.TagInteger, goipp.Integer(0)),
		goipp.MakeAttr("media-top-margin-supported", goipp.TagInteger, goipp.Integer(0)),
		goipp.MakeAttr("media-size-supported", goipp.TagBeginCollection, mediaSizeCollections[0], mediaSizeCollections[1:]...),
		goipp.MakeAttr("media-source-supported", goipp.TagKeyword, goipp.String("auto")),
		goipp.MakeAttr("media-type-supported", goipp.TagKeyword, goipp.String("stationery")),
		goipp.MakeAttr("media-col-supported", goipp.TagKeyword, goipp.String("media-bottom-margin"), goipp.String("media-left-margin"), goipp.String("media-right-margin"), goipp.String("media-size"), goipp.String("media-size-name"), goipp.String("media-source"), goipp.String("media-top-margin"), goipp.String("media-type")),
		goipp.MakeAttr("print-color-mode-default", goipp.TagKeyword, goipp.String(profile.DefaultColorMode)),
		goipp.MakeAttr("print-color-mode-supported", goipp.TagKeyword, colorModes[0], colorModes[1:]...),
		goipp.MakeAttr("print-content-optimize-default", goipp.TagKeyword, goipp.String("auto")),
		goipp.MakeAttr("print-content-optimize-supported", goipp.TagKeyword, goipp.String("auto")),
		goipp.MakeAttr("print-rendering-intent-default", goipp.TagKeyword, goipp.String("auto")),
		goipp.MakeAttr("print-rendering-intent-supported", goipp.TagKeyword, goipp.String("auto")),
		goipp.MakeAttr("sides-default", goipp.TagKeyword, goipp.String(profile.DefaultSides)),
		goipp.MakeAttr("sides-supported", goipp.TagKeyword, sides[0], sides[1:]...),
		goipp.MakeAttr("finishings-default", goipp.TagEnum, goipp.Integer(3)),
		goipp.MakeAttr("finishings-supported", goipp.TagEnum, goipp.Integer(3)),
		goipp.MakeAttr("orientation-requested-default", goipp.TagEnum, goipp.Integer(3)),
		goipp.MakeAttr("orientation-requested-supported", goipp.TagEnum, goipp.Integer(3), goipp.Integer(4)),
		goipp.MakeAttr("print-quality-default", goipp.TagEnum, goipp.Integer(4)),
		goipp.MakeAttr("print-quality-supported", goipp.TagEnum, goipp.Integer(4)),
		goipp.MakeAttr("printer-resolution-default", goipp.TagResolution, goipp.Resolution{Xres: profile.DefaultResolutionDPI, Yres: profile.DefaultResolutionDPI, Units: goipp.UnitsDpi}),
		goipp.MakeAttr("printer-resolution-supported", goipp.TagResolution, resolutionValues[0], resolutionValues[1:]...),
		goipp.MakeAttr("pwg-raster-document-resolution-supported", goipp.TagResolution, resolutionValues[0], resolutionValues[1:]...),
		goipp.MakeAttr("pwg-raster-document-sheet-back", goipp.TagKeyword, goipp.String("normal")),
		goipp.MakeAttr("pwg-raster-document-type-supported", goipp.TagKeyword, goipp.String("sgray_8"), goipp.String("srgb_8")),
		goipp.MakeAttr("job-creation-attributes-supported", goipp.TagKeyword, goipp.String("copies"), goipp.String("document-format"), goipp.String("job-name"), goipp.String("media"), goipp.String("media-col"), goipp.String("orientation-requested"), goipp.String("sides"), goipp.String("print-color-mode"), goipp.String("print-quality"), goipp.String("printer-resolution")),
		goipp.MakeAttr("identify-actions-default", goipp.TagKeyword, goipp.String("display")),
		goipp.MakeAttr("identify-actions-supported", goipp.TagKeyword, goipp.String("display")),
		goipp.MakeAttr("printer-config-change-date-time", goipp.TagDateTime, goipp.Time{Time: s.started}),
		goipp.MakeAttr("printer-config-change-time", goipp.TagInteger, goipp.Integer(0)),
		goipp.MakeAttr("printer-state-change-date-time", goipp.TagDateTime, goipp.Time{Time: s.started}),
		goipp.MakeAttr("printer-state-change-time", goipp.TagInteger, goipp.Integer(0)),
		goipp.MakeAttr("printer-device-id", goipp.TagText, goipp.String(printerDeviceID(printer.DisplayName))),
		goipp.MakeAttr("printer-geo-location", goipp.TagUnknown, goipp.Void{}),
		goipp.MakeAttr("printer-get-attributes-supported", goipp.TagKeyword, goipp.String("document-format")),
		goipp.MakeAttr("printer-icons", goipp.TagURI, goipp.String(webURI+"/icon.png")),
		goipp.MakeAttr("printer-organization", goipp.TagText, goipp.String("RelayPrint")),
		goipp.MakeAttr("printer-organizational-unit", goipp.TagText, goipp.String(s.self.OwnerName)),
		goipp.MakeAttr("printer-supply", goipp.TagString, goipp.Binary("index=1;class=supplyThatIsConsumed;type=ink;unit=percent;maxcapacity=100;level=-2;colorantname=unknown;")),
		goipp.MakeAttr("printer-supply-description", goipp.TagText, goipp.String("Supply level unavailable")),
		goipp.MakeAttr("printer-supply-info-uri", goipp.TagURI, goipp.String(webURI)),
		goipp.MakeAttr("printer-uuid", goipp.TagURI, goipp.String(printerUUID(printer.ID))),
		goipp.MakeAttr("which-jobs-supported", goipp.TagKeyword, goipp.String("completed"), goipp.String("not-completed"), goipp.String("aborted"), goipp.String("canceled"), goipp.String("pending"), goipp.String("pending-held"), goipp.String("processing"), goipp.String("processing-stopped")),
	}
	for _, attr := range attrs {
		if wantsPrinterAttribute(request, attr.Name) {
			response.Printer.Add(attr)
		}
	}
	return response
}

func compactPrinterText(value string, limit int) string {
	value = strings.TrimSpace(value)
	if value == "" {
		value = "Printer"
	}
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	if limit <= 1 {
		return string(runes[:limit])
	}
	return strings.TrimSpace(string(runes[:limit-1])) + "…"
}

func (s *Server) validateJob(request *goipp.Message, printer model.Printer) *goipp.Message {
	format := attrString(request.Operation, "document-format", "application/octet-stream")
	if !supportedDocumentFormat(format) {
		return baseResponse(request, goipp.StatusErrorDocumentFormatNotSupported, "document format is not supported")
	}
	if copies := attrInteger(request.Job, "copies", 1); copies < 1 || copies > maxSupportedCopies() {
		return baseResponse(request, goipp.StatusErrorAttributesOrValues, "copy count is not supported by the host")
	}
	if _, option := printTicketFromRequest(request, printer); option != "" {
		return baseResponse(request, goipp.StatusErrorAttributesOrValues, option+" is not supported by the RelayPrint host")
	}
	return baseResponse(request, goipp.StatusOk, "successful-ok")
}

func (s *Server) createJob(request *goipp.Message, printer model.Printer, deviceID, token, printerURI string) *goipp.Message {
	copies := attrInteger(request.Job, "copies", 1)
	if copies < 1 || copies > maxSupportedCopies() {
		return baseResponse(request, goipp.StatusErrorAttributesOrValues, "copy count is not supported by the host")
	}
	ticket, option := printTicketFromRequest(request, printer)
	if option != "" {
		return baseResponse(request, goipp.StatusErrorAttributesOrValues, option+" is not supported by the RelayPrint host")
	}
	relayJobID, err := identity.RandomID("job")
	if err != nil {
		return baseResponse(request, goipp.StatusErrorInternal, err.Error())
	}
	name := attrString(request.Operation, "job-name", "Untitled print job")
	owner := attrString(request.Operation, "requesting-user-name", deviceID)
	job := model.Job{
		ID: relayJobID, PrinterID: printer.ID, PrinterName: printer.DisplayName,
		OwnerDeviceID: deviceID, OwnerName: owner, DocumentName: name,
		Status: "held", Copies: copies, PrintTicket: ticket,
	}
	if err := s.store.CreateJobLimitedAuthorized(job, maxActiveJobsPerDevice, token); err != nil {
		if errors.Is(err, store.ErrActiveJobLimit) {
			return baseResponse(request, goipp.StatusErrorBusy, "active job limit reached for this device")
		}
		if errors.Is(err, store.ErrPrinterGrantInvalid) {
			return baseResponse(request, goipp.StatusErrorForbidden, "printer grant was revoked before job admission")
		}
		return baseResponse(request, goipp.StatusErrorInternal, "cannot create print job")
	}
	ippJobID, err := s.store.CreateIPPJob(relayJobID, printer.ID)
	if err != nil {
		_ = s.store.UpdateJobStatus(relayJobID, "failed", err.Error())
		return baseResponse(request, goipp.StatusErrorInternal, "cannot allocate IPP job id")
	}
	log.Printf("event=ipp_job_created job_id=%s ipp_job_id=%d printer_id=%s device_id=%s", relayJobID, ippJobID, printer.ID, deviceID)
	go s.expireHeldJob(relayJobID)
	response := baseResponse(request, goipp.StatusOk, "successful-ok")
	for _, attr := range jobAttributes(job, ippJobID, printerURI) {
		response.Job.Add(attr)
	}
	return response
}

func (s *Server) sendDocument(request *goipp.Message, document io.Reader, printer model.Printer, deviceID, token, printerURI string) *goipp.Message {
	jobID := attrInteger(request.Operation, "job-id", 0)
	job, err := s.store.JobByIPPID(jobID)
	if err != nil || job.PrinterID != printer.ID {
		return baseResponse(request, goipp.StatusErrorNotFound, "job not found")
	}
	if job.OwnerDeviceID != deviceID {
		return baseResponse(request, goipp.StatusErrorForbidden, "job belongs to another device")
	}
	if !attrBoolean(request.Operation, "last-document", true) {
		return baseResponse(request, goipp.StatusErrorMultipleJobsNotSupported, "multiple documents are not supported")
	}
	format := attrString(request.Operation, "document-format", "application/octet-stream")
	if !supportedDocumentFormat(format) {
		return baseResponse(request, goipp.StatusErrorDocumentFormatNotSupported, "document format is not supported")
	}
	filePath, response := s.spoolDocument(request, document, format)
	if response != nil {
		return response
	}
	if err := s.store.AttachJobDocumentAuthorized(job.ID, filePath, printer.ID, deviceID, token); err != nil {
		_ = os.Remove(filePath)
		if errors.Is(err, store.ErrPrinterGrantInvalid) {
			return baseResponse(request, goipp.StatusErrorForbidden, "printer grant was revoked before document admission")
		}
		return baseResponse(request, goipp.StatusErrorNotPossible, err.Error())
	}
	log.Printf("event=ipp_document_attached job_id=%s printer_id=%s device_id=%s", job.ID, printer.ID, deviceID)
	go s.queue.Run(job.ID, printer, filePath, job.Copies)
	return baseResponse(request, goipp.StatusOk, "successful-ok")
}

func (s *Server) printJob(request *goipp.Message, document io.Reader, printer model.Printer, deviceID, token, printerURI string) *goipp.Message {
	copies := attrInteger(request.Job, "copies", 1)
	if copies < 1 || copies > maxSupportedCopies() {
		return baseResponse(request, goipp.StatusErrorAttributesOrValues, "copy count is not supported by the host")
	}
	ticket, option := printTicketFromRequest(request, printer)
	if option != "" {
		return baseResponse(request, goipp.StatusErrorAttributesOrValues, option+" is not supported by the RelayPrint host")
	}
	format := attrString(request.Operation, "document-format", "application/octet-stream")
	if !supportedDocumentFormat(format) {
		return baseResponse(request, goipp.StatusErrorDocumentFormatNotSupported, "document format is not supported")
	}
	filePath, spoolResponse := s.spoolDocument(request, document, format)
	if spoolResponse != nil {
		return spoolResponse
	}

	relayJobID, err := identity.RandomID("job")
	if err != nil {
		_ = os.Remove(filePath)
		return baseResponse(request, goipp.StatusErrorInternal, err.Error())
	}
	name := attrString(request.Operation, "job-name", "Untitled print job")
	owner := attrString(request.Operation, "requesting-user-name", deviceID)
	job := model.Job{ID: relayJobID, PrinterID: printer.ID, PrinterName: printer.DisplayName, OwnerDeviceID: deviceID, OwnerName: owner, DocumentName: name, FilePath: filePath, Status: "queued", Copies: copies, PrintTicket: ticket}
	if err := s.store.CreateJobLimitedAuthorized(job, maxActiveJobsPerDevice, token); err != nil {
		_ = os.Remove(filePath)
		if errors.Is(err, store.ErrActiveJobLimit) {
			return baseResponse(request, goipp.StatusErrorBusy, "active job limit reached for this device")
		}
		if errors.Is(err, store.ErrPrinterGrantInvalid) {
			return baseResponse(request, goipp.StatusErrorForbidden, "printer grant was revoked before job admission")
		}
		return baseResponse(request, goipp.StatusErrorInternal, "cannot create print job")
	}
	ippJobID, err := s.store.CreateIPPJob(relayJobID, printer.ID)
	if err != nil {
		_ = s.store.UpdateJobStatus(relayJobID, "failed", err.Error())
		_ = os.Remove(filePath)
		return baseResponse(request, goipp.StatusErrorInternal, "cannot allocate IPP job id")
	}
	log.Printf("event=ipp_job_created job_id=%s ipp_job_id=%d printer_id=%s device_id=%s", relayJobID, ippJobID, printer.ID, deviceID)
	go s.queue.Run(relayJobID, printer, filePath, copies)

	response := baseResponse(request, goipp.StatusOk, "successful-ok")
	for _, attr := range jobAttributes(job, ippJobID, printerURI) {
		response.Job.Add(attr)
	}
	return response
}

func (s *Server) spoolDocument(request *goipp.Message, document io.Reader, format string) (string, *goipp.Message) {
	s.spoolMu.Lock()
	defer s.spoolMu.Unlock()
	usage, err := directorySize(s.spoolDir)
	if err != nil {
		return "", baseResponse(request, goipp.StatusErrorInternal, "cannot inspect spool storage")
	}
	if usage > maxSpoolSize-maxDocumentSize {
		return "", baseResponse(request, goipp.StatusErrorBusy, "RelayPrint spool storage is full")
	}
	fileID, err := identity.RandomID("spool")
	if err != nil {
		return "", baseResponse(request, goipp.StatusErrorInternal, err.Error())
	}
	filePath := filepath.Join(s.spoolDir, fileID+extensionForFormat(format))
	file, err := os.OpenFile(filePath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", baseResponse(request, goipp.StatusErrorInternal, "cannot create spool file")
	}
	written, copyErr := io.Copy(file, io.LimitReader(document, maxDocumentSize+1))
	closeErr := file.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(filePath)
		return "", baseResponse(request, goipp.StatusErrorInternal, "cannot spool document")
	}
	if written == 0 {
		_ = os.Remove(filePath)
		return "", baseResponse(request, goipp.StatusErrorDocumentFormatError, "document is empty")
	}
	if written > maxDocumentSize {
		_ = os.Remove(filePath)
		return "", baseResponse(request, goipp.StatusErrorRequestEntity, "document exceeds 100 MB")
	}
	return filePath, nil
}

func (s *Server) getJobs(request *goipp.Message, printer model.Printer, deviceID, printerURI string) *goipp.Message {
	operation := responseOperationAttrs("successful-ok")
	groups := goipp.Groups{{Tag: goipp.TagOperationGroup, Attrs: operation}}
	state, err := s.store.State(s.self)
	if err != nil {
		return baseResponse(request, goipp.StatusErrorInternal, err.Error())
	}
	for _, job := range state.Jobs {
		if job.PrinterID != printer.ID || job.OwnerDeviceID != deviceID {
			continue
		}
		jobID, err := s.store.IPPJobID(job.ID)
		if err != nil {
			continue
		}
		groups = append(groups, goipp.Group{Tag: goipp.TagJobGroup, Attrs: jobAttributes(job, jobID, printerURI)})
	}
	return goipp.NewMessageWithGroups(request.Version, goipp.Code(goipp.StatusOk), request.RequestID, groups)
}

func (s *Server) getJobAttributes(request *goipp.Message, deviceID, printerURI string) *goipp.Message {
	jobID := attrInteger(request.Operation, "job-id", 0)
	job, err := s.store.JobByIPPID(jobID)
	if err != nil || job.OwnerDeviceID != deviceID {
		return baseResponse(request, goipp.StatusErrorNotFound, "job not found")
	}
	response := baseResponse(request, goipp.StatusOk, "successful-ok")
	for _, attr := range jobAttributes(job, jobID, printerURI) {
		response.Job.Add(attr)
	}
	return response
}

func (s *Server) cancelJob(request *goipp.Message, deviceID string) *goipp.Message {
	jobID := attrInteger(request.Operation, "job-id", 0)
	job, err := s.store.JobByIPPID(jobID)
	if err != nil || job.OwnerDeviceID != deviceID {
		return baseResponse(request, goipp.StatusErrorNotFound, "job not found")
	}
	if err := s.queue.Cancel(job.ID, deviceID, false); err != nil {
		return baseResponse(request, goipp.StatusErrorNotPossible, err.Error())
	}
	log.Printf("event=ipp_job_cancelled job_id=%s", job.ID)
	return baseResponse(request, goipp.StatusOk, "successful-ok")
}

func (s *Server) cancelMyJobs(request *goipp.Message, printer model.Printer, deviceID string) *goipp.Message {
	jobs, err := s.store.JobsForDevice(printer.ID, deviceID)
	if err != nil {
		return baseResponse(request, goipp.StatusErrorInternal, err.Error())
	}
	for _, job := range jobs {
		if isActiveIPPJob(job.Status) {
			if err := s.queue.Cancel(job.ID, deviceID, false); err != nil {
				return baseResponse(request, goipp.StatusErrorNotPossible, err.Error())
			}
		}
	}
	return baseResponse(request, goipp.StatusOk, "successful-ok")
}

func (s *Server) closeJob(request *goipp.Message, deviceID string) *goipp.Message {
	jobID := attrInteger(request.Operation, "job-id", 0)
	job, err := s.store.JobByIPPID(jobID)
	if err != nil || job.OwnerDeviceID != deviceID {
		return baseResponse(request, goipp.StatusErrorNotFound, "job not found")
	}
	if job.Status == "held" {
		return baseResponse(request, goipp.StatusErrorNotPossible, "job has no document")
	}
	return baseResponse(request, goipp.StatusOk, "successful-ok")
}

func (s *Server) expireHeldJob(jobID string) {
	timer := time.NewTimer(2 * time.Minute)
	defer timer.Stop()
	<-timer.C
	job, err := s.store.Job(jobID)
	if err == nil && job.Status == "held" {
		_ = s.store.CancelJob(jobID)
		log.Printf("event=ipp_job_expired job_id=%s reason=document_timeout", jobID)
	}
}

func directorySize(path string) (int64, error) {
	entries, err := os.ReadDir(path)
	if err != nil {
		return 0, err
	}
	var total int64
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return 0, err
		}
		total += info.Size()
	}
	return total, nil
}

func maxSupportedCopies() int {
	if runtime.GOOS == "windows" {
		return 1
	}
	return 99
}

func baseResponse(request *goipp.Message, status goipp.Status, message string) *goipp.Message {
	response := goipp.NewResponse(request.Version, status, request.RequestID)
	response.Operation = responseOperationAttrs(message)
	return response
}

func responseOperationAttrs(message string) goipp.Attributes {
	return goipp.Attributes{
		goipp.MakeAttr("attributes-charset", goipp.TagCharset, goipp.String("utf-8")),
		goipp.MakeAttr("attributes-natural-language", goipp.TagLanguage, goipp.String("en")),
		goipp.MakeAttr("status-message", goipp.TagText, goipp.String(message)),
	}
}

func (s *Server) writeResponse(w http.ResponseWriter, response *goipp.Message) {
	payload, err := response.EncodeBytes()
	if err != nil {
		log.Printf("event=ipp_response_encode_failed request_id=%d status=%v", response.RequestID, goipp.Status(response.Code))
		http.Error(w, "could not encode IPP response", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", goipp.ContentType)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(payload); err != nil {
		log.Printf("event=ipp_response_write_failed request_id=%d", response.RequestID)
	}
}

func jobAttributes(job model.Job, jobID int, printerURI string) goipp.Attributes {
	state := 3
	reason := "job-incoming"
	switch job.Status {
	case "held":
		state, reason = 4, "job-data-insufficient"
	case "printing":
		state, reason = 5, "job-printing"
	case "stopped":
		state, reason = 6, "job-stopped"
	case "cancelling":
		state, reason = 6, "processing-to-stop-point"
	case "completed":
		state, reason = 9, "job-completed-successfully"
	case "cancelled":
		state, reason = 7, "job-canceled-by-user"
	case "failed":
		state, reason = 8, "aborted-by-system"
	case "unknown":
		state, reason = 6, "job-stopped"
	}
	jobURI := printerURI + "/jobs/" + strconv.Itoa(jobID)
	return goipp.Attributes{
		goipp.MakeAttr("job-uri", goipp.TagURI, goipp.String(jobURI)),
		goipp.MakeAttr("job-id", goipp.TagInteger, goipp.Integer(jobID)),
		goipp.MakeAttr("job-printer-uri", goipp.TagURI, goipp.String(printerURI)),
		goipp.MakeAttr("job-name", goipp.TagName, goipp.String(job.DocumentName)),
		goipp.MakeAttr("job-originating-user-name", goipp.TagName, goipp.String(job.OwnerName)),
		goipp.MakeAttr("job-state", goipp.TagEnum, goipp.Integer(state)),
		goipp.MakeAttr("job-state-reasons", goipp.TagKeyword, goipp.String(reason)),
		goipp.MakeAttr("copies", goipp.TagInteger, goipp.Integer(job.Copies)),
	}
}

func attrString(attrs goipp.Attributes, name, fallback string) string {
	for _, attr := range attrs {
		if attr.Name == name && len(attr.Values) > 0 {
			value := strings.TrimSpace(attr.Values[0].V.String())
			if value != "" {
				return value
			}
			return fallback
		}
	}
	return fallback
}

func hasAttribute(attrs goipp.Attributes, name string) bool {
	for _, attr := range attrs {
		if attr.Name == name {
			return true
		}
	}
	return false
}

func printTicketFromRequest(request *goipp.Message, printer model.Printer) (model.PrintTicket, string) {
	profile := normalizedPrinterProfile(printer)
	media := profileMedia(profile, profile.DefaultMedia)
	ticket := model.PrintTicket{
		MediaName: media.Name, WidthMicrons: media.WidthMicrons, HeightMicrons: media.HeightMicrons,
		Orientation: 3, Sides: profile.DefaultSides, ColorMode: profile.DefaultColorMode,
		Quality: 4, ResolutionDPI: profile.DefaultResolutionDPI,
	}
	if hasAttribute(request.Job, "page-ranges") {
		return model.PrintTicket{}, "page-ranges"
	}
	for _, option := range []string{"finishings", "job-hold-until", "multiple-document-handling", "number-up", "output-bin", "sheet-collate"} {
		if hasAttribute(request.Job, option) {
			return model.PrintTicket{}, option
		}
	}
	if requested := attrString(request.Job, "media", ""); requested != "" {
		selected := profileMedia(profile, requested)
		if selected.Name != requested {
			return model.PrintTicket{}, "media"
		}
		ticket.MediaName, ticket.WidthMicrons, ticket.HeightMicrons = selected.Name, selected.WidthMicrons, selected.HeightMicrons
	}
	if hasAttribute(request.Job, "media-col") {
		collection, ok := attrCollection(request.Job, "media-col")
		if !ok {
			return model.PrintTicket{}, "media-col"
		}
		selected, valid := mediaFromCollection(collection, profile)
		if !valid {
			return model.PrintTicket{}, "media-col"
		}
		ticket.MediaName, ticket.WidthMicrons, ticket.HeightMicrons = selected.Name, selected.WidthMicrons, selected.HeightMicrons
	}
	if hasAttribute(request.Job, "orientation-requested") {
		ticket.Orientation = attrInteger(request.Job, "orientation-requested", 0)
		if ticket.Orientation != 3 && ticket.Orientation != 4 {
			return model.PrintTicket{}, "orientation-requested"
		}
	}
	if hasAttribute(request.Job, "sides") {
		ticket.Sides = attrString(request.Job, "sides", "")
		if !containsString(profile.Sides, ticket.Sides) {
			return model.PrintTicket{}, "sides"
		}
	}
	if hasAttribute(request.Job, "print-color-mode") {
		ticket.ColorMode = attrString(request.Job, "print-color-mode", "")
		if !containsString(profile.ColorModes, ticket.ColorMode) {
			return model.PrintTicket{}, "print-color-mode"
		}
	}
	for _, option := range []string{"print-content-optimize", "print-rendering-intent"} {
		if hasAttribute(request.Job, option) && attrString(request.Job, option, "") != "auto" {
			return model.PrintTicket{}, option
		}
	}
	if hasAttribute(request.Job, "print-scaling") && attrString(request.Job, "print-scaling", "") != "auto" {
		return model.PrintTicket{}, "print-scaling"
	}
	if hasAttribute(request.Job, "print-quality") {
		ticket.Quality = attrInteger(request.Job, "print-quality", 0)
		if ticket.Quality != 4 {
			return model.PrintTicket{}, "print-quality"
		}
	}
	if hasAttribute(request.Job, "printer-resolution") {
		resolution, ok := attrResolutionDPI(request.Job, "printer-resolution")
		if !ok || !containsInt(profile.ResolutionsDPI, resolution) {
			return model.PrintTicket{}, "printer-resolution"
		}
		ticket.ResolutionDPI = resolution
	}
	return ticket, ""
}

func normalizedPrinterProfile(printer model.Printer) model.PrinterPrintProfile {
	input := printer.PrintProfile
	profile := model.PrinterPrintProfile{}
	for _, media := range input.Media {
		if len(profile.Media) >= 128 {
			break
		}
		if validMediaSize(media) && profileMedia(profile, media.Name).Name == "" {
			profile.Media = append(profile.Media, media)
		}
	}
	if len(profile.Media) == 0 {
		profile.Media = []model.MediaSize{
			{Name: "iso_a4_210x297mm", WidthMicrons: 210000, HeightMicrons: 297000},
			{Name: "na_letter_8.5x11in", WidthMicrons: 215900, HeightMicrons: 279400},
		}
	}
	profile.DefaultMedia = input.DefaultMedia
	if profileMedia(profile, profile.DefaultMedia).Name == "" {
		profile.DefaultMedia = profile.Media[0].Name
	}
	for _, mode := range input.ColorModes {
		if (mode == "monochrome" || mode == "color") && !containsString(profile.ColorModes, mode) {
			profile.ColorModes = append(profile.ColorModes, mode)
		}
	}
	if len(profile.ColorModes) == 0 {
		profile.ColorModes = []string{"monochrome"}
		if hasCapability(printer, "color") {
			profile.ColorModes = append(profile.ColorModes, "color")
		}
	}
	profile.DefaultColorMode = input.DefaultColorMode
	if !containsString(profile.ColorModes, profile.DefaultColorMode) {
		profile.DefaultColorMode = profile.ColorModes[0]
	}
	for _, sides := range input.Sides {
		if (sides == "one-sided" || sides == "two-sided-long-edge" || sides == "two-sided-short-edge") && !containsString(profile.Sides, sides) {
			profile.Sides = append(profile.Sides, sides)
		}
	}
	if len(profile.Sides) == 0 {
		profile.Sides = []string{"one-sided"}
		if hasExactCapability(printer, "duplex") {
			profile.Sides = append(profile.Sides, "two-sided-long-edge", "two-sided-short-edge")
		}
	}
	profile.DefaultSides = input.DefaultSides
	if !containsString(profile.Sides, profile.DefaultSides) {
		profile.DefaultSides = profile.Sides[0]
	}
	for _, dpi := range input.ResolutionsDPI {
		if len(profile.ResolutionsDPI) >= 32 {
			break
		}
		if dpi >= 72 && dpi <= 2400 && !containsInt(profile.ResolutionsDPI, dpi) {
			profile.ResolutionsDPI = append(profile.ResolutionsDPI, dpi)
		}
	}
	if len(profile.ResolutionsDPI) == 0 {
		profile.ResolutionsDPI = []int{300}
	}
	profile.DefaultResolutionDPI = input.DefaultResolutionDPI
	if !containsInt(profile.ResolutionsDPI, profile.DefaultResolutionDPI) {
		profile.DefaultResolutionDPI = profile.ResolutionsDPI[0]
	}
	return profile
}

func stringValues(values []string) []goipp.Value {
	result := make([]goipp.Value, 0, len(values))
	for _, value := range values {
		result = append(result, goipp.String(value))
	}
	return result
}

func mediaSizeAttributes(media model.MediaSize) goipp.Attributes {
	return goipp.Attributes{
		goipp.MakeAttr("x-dimension", goipp.TagInteger, goipp.Integer(media.WidthMicrons/10)),
		goipp.MakeAttr("y-dimension", goipp.TagInteger, goipp.Integer(media.HeightMicrons/10)),
	}
}

func mediaCollectionAttributes(media model.MediaSize) goipp.Attributes {
	return goipp.Attributes{
		goipp.MakeAttr("media-key", goipp.TagKeyword, goipp.String(media.Name)),
		goipp.MakeAttr("media-size-name", goipp.TagKeyword, goipp.String(media.Name)),
		goipp.MakeAttr("media-size", goipp.TagBeginCollection, goipp.Collection(mediaSizeAttributes(media))),
		goipp.MakeAttr("media-bottom-margin", goipp.TagInteger, goipp.Integer(0)),
		goipp.MakeAttr("media-left-margin", goipp.TagInteger, goipp.Integer(0)),
		goipp.MakeAttr("media-right-margin", goipp.TagInteger, goipp.Integer(0)),
		goipp.MakeAttr("media-top-margin", goipp.TagInteger, goipp.Integer(0)),
		goipp.MakeAttr("media-type", goipp.TagKeyword, goipp.String("stationery")),
	}
}

func attrCollection(attrs goipp.Attributes, name string) (goipp.Attributes, bool) {
	for _, attr := range attrs {
		if attr.Name == name && len(attr.Values) > 0 {
			if collection, ok := attr.Values[0].V.(goipp.Collection); ok {
				return goipp.Attributes(collection), true
			}
			return nil, false
		}
	}
	return nil, false
}

func mediaFromCollection(collection goipp.Attributes, profile model.PrinterPrintProfile) (model.MediaSize, bool) {
	for _, margin := range []string{"media-bottom-margin", "media-left-margin", "media-right-margin", "media-top-margin"} {
		if hasAttribute(collection, margin) && attrInteger(collection, margin, -1) != 0 {
			return model.MediaSize{}, false
		}
	}
	if hasAttribute(collection, "media-source") && attrString(collection, "media-source", "") != "auto" {
		return model.MediaSize{}, false
	}
	if hasAttribute(collection, "media-type") && attrString(collection, "media-type", "") != "stationery" {
		return model.MediaSize{}, false
	}
	name := attrString(collection, "media-size-name", "")
	if name == "" {
		name = attrString(collection, "media-key", "")
	}
	selected := profileMedia(profile, name)
	if size, ok := attrCollection(collection, "media-size"); ok {
		width := attrInteger(size, "x-dimension", 0) * 10
		height := attrInteger(size, "y-dimension", 0) * 10
		candidate := model.MediaSize{Name: name, WidthMicrons: width, HeightMicrons: height}
		if !validMediaSize(candidate) {
			return model.MediaSize{}, false
		}
		if selected.Name != "" && (selected.WidthMicrons != candidate.WidthMicrons || selected.HeightMicrons != candidate.HeightMicrons) {
			return model.MediaSize{}, false
		}
		return candidate, true
	}
	return selected, selected.Name != ""
}

func profileMedia(profile model.PrinterPrintProfile, name string) model.MediaSize {
	for _, media := range profile.Media {
		if media.Name == name {
			return media
		}
	}
	return model.MediaSize{}
}

func validMediaSize(media model.MediaSize) bool {
	if media.Name != "" && !validMediaName(media.Name) {
		return false
	}
	return media.WidthMicrons >= 10000 && media.WidthMicrons <= 2000000 && media.HeightMicrons >= 10000 && media.HeightMicrons <= 2000000
}

func validMediaName(value string) bool {
	if len(value) > 128 {
		return false
	}
	for _, char := range value {
		if (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') || (char >= '0' && char <= '9') || strings.ContainsRune("_.-", char) {
			continue
		}
		return false
	}
	return true
}

func attrResolutionDPI(attrs goipp.Attributes, name string) (int, bool) {
	for _, attr := range attrs {
		if attr.Name != name || len(attr.Values) == 0 {
			continue
		}
		resolution, ok := attr.Values[0].V.(goipp.Resolution)
		if !ok || resolution.Units != goipp.UnitsDpi || resolution.Xres != resolution.Yres {
			return 0, false
		}
		return resolution.Xres, true
	}
	return 0, false
}

func containsString(values []string, expected string) bool {
	for _, value := range values {
		if value == expected {
			return true
		}
	}
	return false
}

func containsInt(values []int, expected int) bool {
	for _, value := range values {
		if value == expected {
			return true
		}
	}
	return false
}

func hasExactCapability(printer model.Printer, expected string) bool {
	for _, capability := range printer.Capabilities {
		if strings.EqualFold(strings.TrimSpace(capability), expected) {
			return true
		}
	}
	return false
}

func attrInteger(attrs goipp.Attributes, name string, fallback int) int {
	for _, attr := range attrs {
		if attr.Name == name && len(attr.Values) > 0 {
			if value, ok := attr.Values[0].V.(goipp.Integer); ok {
				return int(value)
			}
		}
	}
	return fallback
}

func attrBoolean(attrs goipp.Attributes, name string, fallback bool) bool {
	for _, attr := range attrs {
		if attr.Name == name && len(attr.Values) > 0 {
			if value, ok := attr.Values[0].V.(goipp.Boolean); ok {
				return bool(value)
			}
		}
	}
	return fallback
}

func wantsPrinterAttribute(request *goipp.Message, name string) bool {
	foundRequest := false
	wantDescription := false
	for _, attr := range request.Operation {
		if attr.Name != "requested-attributes" {
			continue
		}
		foundRequest = true
		for _, value := range attr.Values {
			requested := strings.ToLower(strings.TrimSpace(value.V.String()))
			switch requested {
			case "all":
				return true
			case "printer-description":
				wantDescription = true
			default:
				if requested == strings.ToLower(name) {
					return true
				}
			}
		}
	}
	if !foundRequest {
		return true
	}
	if !wantDescription {
		return false
	}
	switch name {
	case "copies-default", "copies-supported", "media-col-database":
		return false
	default:
		return true
	}
}

func printerUUID(printerID string) string {
	digest := sha256.Sum256([]byte("relayprint:" + printerID))
	digest[6] = (digest[6] & 0x0f) | 0x50
	digest[8] = (digest[8] & 0x3f) | 0x80
	return fmt.Sprintf("urn:uuid:%x-%x-%x-%x-%x", digest[0:4], digest[4:6], digest[6:8], digest[8:10], digest[10:16])
}

func printerDeviceID(displayName string) string {
	safeName := strings.NewReplacer(";", " ", ":", " ").Replace(displayName)
	commands := "PDF,PWG_RASTER,JPEG"
	if runtime.GOOS == "windows" {
		commands = "PDF"
	}
	return "MFG:RelayPrint;MDL:" + safeName + ";CMD:" + commands + ";"
}

func supportedDocumentFormat(format string) bool {
	for _, supported := range documentFormatsForOS(runtime.GOOS) {
		if strings.EqualFold(format, supported) {
			return true
		}
	}
	return runtime.GOOS != "windows" && strings.EqualFold(format, "application/octet-stream")
}

func documentFormatsForOS(goos string) []string {
	if goos == "windows" {
		return []string{"application/pdf"}
	}
	return []string{"application/pdf", "image/pwg-raster", "image/jpeg", "image/png"}
}

func isActiveIPPJob(status string) bool {
	switch status {
	case "held", "queued", "printing", "stopped", "cancelling":
		return true
	default:
		return false
	}
}

func extensionForFormat(format string) string {
	switch strings.ToLower(format) {
	case "application/pdf":
		return ".pdf"
	case "image/jpeg":
		return ".jpg"
	case "image/png":
		return ".png"
	case "image/pwg-raster":
		return ".pwg"
	default:
		return ".bin"
	}
}

func hasCapability(printer model.Printer, needle string) bool {
	for _, capability := range printer.Capabilities {
		if strings.Contains(strings.ToLower(capability), needle) {
			return true
		}
	}
	return false
}
