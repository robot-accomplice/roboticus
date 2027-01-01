// Code organization: part of package calsim, split from store.go (~500-line cap).
//
// This file holds the HTTP transport. It answers the four request shapes that
// internal/calendar sends, and no others:
//
//  1. REPORT on the collection, with a calendar-query that carries a time-range.
//  2. GET on a resource, which answers the document and the ETag header.
//  3. PUT on a resource, under If-None-Match: * or If-Match.
//  4. DELETE on a resource, under If-Match.
//
// There is no PROPFIND handler. The engine's client never sends one, and a
// handler written from the specification rather than from the caller answers
// requests nothing makes. That is the failure this package exists to avoid.
package calsim

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"roboticus/internal/calendar"
)

// icalUTCLayout is the iCalendar UTC date-time form. The client writes the
// time-range bounds in it, so the handler must read them back in it.
const icalUTCLayout = "20060102T150405Z"

// requestMaxBytes caps a request body. The simulator runs inside a test, so the
// cap exists to fail a runaway write fast rather than to defend a port.
const requestMaxBytes = 8 << 20

// Server is the simulator listening on a port.
type Server struct {
	store    *Store
	listener net.Listener
	srv      *http.Server
	wg       sync.WaitGroup
}

// ListenHTTP starts the simulator on 127.0.0.1 at the given port.
//
// Port 0 binds an ephemeral port, which is what a test wants: a fixed port
// makes two tests that run at the same time fight over it, and the failure
// appears in whichever test lost. Read the bound port back with Port or
// CalendarURL.
func ListenHTTP(s *Store, port int) (*Server, error) {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return nil, fmt.Errorf("listen caldav: %w", err)
	}
	srv := &Server{store: s, listener: ln, srv: &http.Server{
		Handler:           Handler(s),
		ReadHeaderTimeout: 5 * time.Second,
	}}
	srv.wg.Add(1)
	go func() {
		defer srv.wg.Done()
		_ = srv.srv.Serve(ln)
	}()
	return srv, nil
}

// Addr is the bound address.
func (s *Server) Addr() string { return s.listener.Addr().String() }

// Port is the bound port.
func (s *Server) Port() int { return s.listener.Addr().(*net.TCPAddr).Port }

// CalendarURL is the collection URL, which is what calendar.Config takes.
func (s *Server) CalendarURL() string {
	return "http://" + s.Addr() + s.store.Collection()
}

// Close stops the server and waits for it.
func (s *Server) Close() error {
	err := s.srv.Close()
	s.wg.Wait()
	return err
}

// Handler routes a request by path and method.
//
// A request to the collection itself is a REPORT. A request under it names one
// resource. The handler is exposed apart from the listener so a test can mount
// it on its own transport.
func Handler(s *Store) http.Handler {
	collection := s.Collection()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackHost(r.Host) {
			http.Error(w, "the simulator answers loopback hosts only", http.StatusForbidden)
			return
		}
		path := r.URL.EscapedPath()
		if path == collection {
			if r.Method != "REPORT" {
				http.Error(w, "the collection answers REPORT only", http.StatusMethodNotAllowed)
				return
			}
			report(w, r, s)
			return
		}
		href, ok := strings.CutPrefix(path, collection)
		if !ok || href == "" || strings.Contains(href, "/") {
			http.Error(w, "no such collection member", http.StatusNotFound)
			return
		}

		switch r.Method {
		case http.MethodGet:
			get(w, s, href)
		case http.MethodPut:
			put(w, r, s, href)
		case http.MethodDelete:
			del(w, r, s, href)
		default:
			http.Error(w, "a resource answers GET, PUT and DELETE only", http.StatusMethodNotAllowed)
		}
	})
}

// isLoopbackHost reports whether the Host header names the loopback interface.
//
// The listener binds 127.0.0.1, so no other machine reaches it. A web page the
// operator visits does: the page resolves its own name to 127.0.0.1 and the
// browser sends the request with that name in the Host header. The simulator
// checks no credential, so without this guard the page reads and writes the
// collection. The name in the header is what separates the two cases.
//
// The port is not checked. The handler is mounted on test transports that bind
// their own port, and the attack the guard stops does not turn on the port.
func isLoopbackHost(host string) bool {
	name, _, err := net.SplitHostPort(host)
	if err != nil {
		name = host
	}
	switch strings.ToLower(strings.Trim(name, "[]")) {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}

// get answers the document and the ETag header.
func get(w http.ResponseWriter, s *Store, href string) {
	res, ok := s.Get(href)
	if !ok {
		http.Error(w, "no resource at that href", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "text/calendar; charset=utf-8")
	w.Header().Set("ETag", quote(res.ETag))
	_, _ = io.WriteString(w, res.Data)
}

// put applies a conditional write.
func put(w http.ResponseWriter, r *http.Request, s *Store, href string) {
	body, err := io.ReadAll(io.LimitReader(r.Body, requestMaxBytes))
	if err != nil {
		http.Error(w, "reading the request body", http.StatusBadRequest)
		return
	}

	res, err := s.Put(href, string(body), precondition(r))
	if err != nil {
		writeStoreError(w, err)
		return
	}
	w.Header().Set("ETag", quote(res.ETag))

	// Every successful write answers 204. A real server answers 201 on a create
	// and 204 on an update, and the client reads neither: apart from 412 it
	// tells 2xx from everything else and nothing more. A create that answered
	// 201 here would be a branch no test could observe through the client.
	w.WriteHeader(http.StatusNoContent)
}

// del applies a conditional delete.
func del(w http.ResponseWriter, r *http.Request, s *Store, href string) {
	if err := s.Delete(href, unquote(r.Header.Get("If-Match"))); err != nil {
		writeStoreError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// precondition reads the conditional headers the client sends.
func precondition(r *http.Request) Precondition {
	if strings.TrimSpace(r.Header.Get("If-None-Match")) == "*" {
		return Precondition{IfNoneMatchAny: true}
	}
	return Precondition{IfMatch: unquote(r.Header.Get("If-Match"))}
}

// writeStoreError maps the two store errors onto the two statuses the client
// tells apart. 412 is the only status the client reads as its own error, so a
// failed precondition must carry it and nothing else may.
func writeStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrConflict):
		http.Error(w, err.Error(), http.StatusPreconditionFailed)
	case errors.Is(err, ErrNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	default:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// quote writes an etag as an entity tag. The store keeps the bare value and the
// wire form is quoted.
func quote(etag string) string { return `"` + etag + `"` }

// unquote reads an entity tag back to the bare value the store keeps.
func unquote(etag string) string {
	v := strings.TrimSpace(etag)
	v = strings.TrimPrefix(v, "W/")
	return strings.Trim(v, `"`)
}

// propName captures the name of one requested property.
type propName struct{ XMLName xml.Name }

// timeRange is the bound pair of a calendar-query filter.
type timeRange struct {
	Start string `xml:"start,attr"`
	End   string `xml:"end,attr"`
}

// compFilter is one level of the component filter. The client nests VEVENT
// inside VCALENDAR and hangs the time-range off the inner level, so the type
// carries itself.
type compFilter struct {
	Name  string      `xml:"name,attr"`
	Comp  *compFilter `xml:"urn:ietf:params:xml:ns:caldav comp-filter"`
	Range *timeRange  `xml:"urn:ietf:params:xml:ns:caldav time-range"`
}

// calendarQuery is the REPORT body.
type calendarQuery struct {
	XMLName xml.Name `xml:"urn:ietf:params:xml:ns:caldav calendar-query"`
	Prop    struct {
		Names []propName `xml:",any"`
	} `xml:"DAV: prop"`
	Filter struct {
		Comp compFilter `xml:"urn:ietf:params:xml:ns:caldav comp-filter"`
	} `xml:"urn:ietf:params:xml:ns:caldav filter"`
}

// bounds walks the nested comp-filters and returns the innermost time-range.
func (q calendarQuery) bounds() (start, end time.Time, err error) {
	var found *timeRange
	for c := &q.Filter.Comp; c != nil; c = c.Comp {
		if c.Range != nil {
			found = c.Range
		}
	}
	if found == nil {
		return time.Time{}, time.Time{}, nil
	}
	if start, err = time.Parse(icalUTCLayout, found.Start); err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("the time-range start %q: %w", found.Start, err)
	}
	if end, err = time.Parse(icalUTCLayout, found.End); err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("the time-range end %q: %w", found.End, err)
	}
	return start, end, nil
}

// report answers a calendar-query with a multistatus.
func report(w http.ResponseWriter, r *http.Request, s *Store) {
	body, err := io.ReadAll(io.LimitReader(r.Body, requestMaxBytes))
	if err != nil {
		http.Error(w, "reading the request body", http.StatusBadRequest)
		return
	}
	var q calendarQuery
	if err := xml.Unmarshal(body, &q); err != nil {
		http.Error(w, "parsing the calendar-query: "+err.Error(), http.StatusBadRequest)
		return
	}
	start, end, err := q.bounds()
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8" ?>` + "\n")
	b.WriteString(`<D:multistatus xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">` + "\n")
	for _, res := range s.List() {
		keep, err := inRange(res.Data, start, end)
		if err != nil {
			http.Error(w, fmt.Sprintf("%q: %v", res.Href, err), http.StatusInternalServerError)
			return
		}
		if !keep {
			continue
		}
		writeResponse(&b, s.Collection()+res.Href, res, q.Prop.Names)
	}
	b.WriteString("</D:multistatus>\n")

	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.WriteHeader(http.StatusMultiStatus)
	_, _ = io.WriteString(w, b.String())
}

// inRange reports whether the resource holds an event inside the bounds.
//
// The test is half open: an event that ends exactly at the range start is
// outside the range, and an event that starts exactly at the range end is
// outside it. That is the rule the client documents, and a simulator that used
// a closed test would hide a boundary defect in the caller.
//
// The parse lives here and not in the store, because the range belongs to the
// one request and the store holds documents rather than events.
func inRange(data string, start, end time.Time) (bool, error) {
	if start.IsZero() && end.IsZero() {
		return true, nil
	}
	events, err := calendar.ParseCalendar(data, time.UTC)
	if err != nil {
		return false, fmt.Errorf("parsing the stored resource: %w", err)
	}
	for _, ev := range events {
		if ev.Start.Before(end) && ev.End.After(start) {
			return true, nil
		}
	}
	return false, nil
}

// writeResponse writes one response element.
//
// A response carries one propstat for each status. The properties the store
// holds sit in a 200 block, and every other requested property sits in a 404
// block beside it. The 404 block is derived from the request and not invented:
// it names the properties that were asked for and are not here.
func writeResponse(b *strings.Builder, href string, res Resource, asked []propName) {
	var missing []xml.Name
	etag, data := false, false
	for _, p := range asked {
		switch {
		case p.XMLName.Space == "DAV:" && p.XMLName.Local == "getetag":
			etag = true
		case p.XMLName.Space == "urn:ietf:params:xml:ns:caldav" && p.XMLName.Local == "calendar-data":
			data = true
		default:
			missing = append(missing, p.XMLName)
		}
	}

	b.WriteString("  <D:response>\n")
	fmt.Fprintf(b, "    <D:href>%s</D:href>\n", escape(href))
	if etag || data {
		b.WriteString("    <D:propstat>\n      <D:prop>\n")
		if etag {
			fmt.Fprintf(b, "        <D:getetag>%s</D:getetag>\n", escape(quote(res.ETag)))
		}
		if data {
			fmt.Fprintf(b, "        <C:calendar-data>%s</C:calendar-data>\n", escape(res.Data))
		}
		b.WriteString("      </D:prop>\n      <D:status>HTTP/1.1 200 OK</D:status>\n    </D:propstat>\n")
	}
	if len(missing) > 0 {
		b.WriteString("    <D:propstat>\n      <D:prop>\n")
		for _, name := range missing {
			fmt.Fprintf(b, "        <%s/>\n", qualify(name))
		}
		b.WriteString("      </D:prop>\n      <D:status>HTTP/1.1 404 Not Found</D:status>\n    </D:propstat>\n")
	}
	b.WriteString("  </D:response>\n")
}

// qualify names a property with the prefix its namespace was bound to.
func qualify(name xml.Name) string {
	switch name.Space {
	case "DAV:":
		return "D:" + name.Local
	case "urn:ietf:params:xml:ns:caldav":
		return "C:" + name.Local
	}
	return fmt.Sprintf("X:%s xmlns:X=%q", name.Local, name.Space)
}

// escape writes text that is safe inside an element. A calendar document holds
// no XML, but it does hold characters that would end an element early.
func escape(text string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(text))
	return b.String()
}
