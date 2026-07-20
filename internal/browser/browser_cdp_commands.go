// Code organization: part of package browser, split from browser.go (~500-line cap).
package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

func (b *Browser) cdpURL(path string) string {
	return fmt.Sprintf("http://127.0.0.1:%d%s", b.cfg.CDPPort, path)
}

func (b *Browser) cdpNavigate(ctx context.Context, url string) ActionResult {
	if b.session == nil {
		return ActionResult{Action: ActionNavigate, Error: "no CDP session"}
	}
	// Read-first contract: refuse a URL the agent never observed (a fabricated deep link), steering it
	// to read the page and follow a real ref. The first entry to a site and any observed link pass.
	if b.cfg.RequireObservedNavigation && !b.nav.allowNavigate(url) {
		return ActionResult{Action: ActionNavigate, Error: navReadFirstError(url)}
	}
	result, err := b.session.SendCommand(ctx, "Page.navigate", map[string]string{"url": url})
	if err != nil {
		return ActionResult{Action: ActionNavigate, Error: err.Error()}
	}
	b.nav.setCurrent(url)
	// New page: the prior page's refs are gone, so a selector is again the agent's only lever until it
	// reads this page. Disarm the selector curb until the next browser_read_page.
	b.nav.clearReadStamped()
	return ActionResult{Action: ActionNavigate, Success: true, Data: result}
}

func (b *Browser) cdpEvaluate(ctx context.Context, script string) ActionResult {
	if b.session == nil {
		return ActionResult{Action: ActionEvaluate, Error: "no CDP session"}
	}
	result, err := b.session.SendCommand(ctx, "Runtime.evaluate", map[string]any{
		"expression":    script,
		"returnByValue": true,
	})
	if err != nil {
		return ActionResult{Action: ActionEvaluate, Error: err.Error()}
	}
	// A CDP protocol success still carries an IN-PAGE exception (bad/stale selector, thrown
	// TypeError) in exceptionDetails. Treat that as a FAILED action rather than reporting fabricated
	// success — a browser_type whose el.value=... threw did NOT fill the field, and reporting success
	// would let the agent believe an application was submitted when nothing was actuated.
	if msg := evalExceptionText(result); msg != "" {
		return ActionResult{Action: ActionEvaluate, Error: msg}
	}
	return ActionResult{Action: ActionEvaluate, Success: true, Data: result}
}

// evalExceptionText extracts a human-readable message from a Runtime.evaluate result's
// exceptionDetails, or "" if the script completed without throwing.
func evalExceptionText(result json.RawMessage) string {
	var r struct {
		ExceptionDetails *struct {
			Text      string `json:"text"`
			Exception *struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(result, &r); err != nil || r.ExceptionDetails == nil {
		return ""
	}
	if r.ExceptionDetails.Exception != nil && r.ExceptionDetails.Exception.Description != "" {
		return r.ExceptionDetails.Exception.Description
	}
	if r.ExceptionDetails.Text != "" {
		return r.ExceptionDetails.Text
	}
	return "script raised an exception in the page"
}

func (b *Browser) cdpScreenshot(ctx context.Context) ActionResult {
	if b.session == nil {
		return ActionResult{Action: ActionScreenshot, Error: "no CDP session"}
	}
	result, err := b.session.SendCommand(ctx, "Page.captureScreenshot", map[string]string{"format": "png"})
	if err != nil {
		return ActionResult{Action: ActionScreenshot, Error: err.Error()}
	}
	return ActionResult{Action: ActionScreenshot, Success: true, Data: result}
}

// readPageJS enumerates the current page's VISIBLE, actionable elements, stamps each with a stable
// data-rbt-ref so a later click/type can find it back, and returns a bounded, PII-safe record set
// (no input values; href pathname only). This turns read_page into the single source of real element
// references so the agent targets observed elements instead of guessing CSS selectors.
//
// The `name` chain is the field's IDENTITY. It was aria-label -> name attr -> placeholder ->
// textContent, which names a label-only field "": an <input> is a void element with no textContent,
// Angular reactive forms bind via formControlName and set no name attr, and neither aria-label nor
// placeholder is required of anyone. Verified by running this JS against a real DOM; scoped to forms
// setting none of those attributes (a plain HTML form with name="firstname" was always named, and a
// <select> is named by its option text).
//
// NOT the cause of the 2026-07-16 gate failures, despite an earlier claim in this comment that it
// was. The record refutes that: at 14:30:49 the agent read the listing page (16.5KB, untruncated),
// clicked e33 "Apply", did NOT re-read, and typed identity into e34..e40 -- which that read shows
// were "Price estimate from example-target.test", "See my results", "Example Vendor AG", "See vendor profile", "4
// jobs". Every one of them NAMED. It walked forward from the ref it had just clicked and ignored the
// names entirely. This chain fixes a real defect that had no part in that incident; the stale-ref
// re-read gap did.
//
// Order, strongest statement of identity first:
//  1. aria-label      -- the author naming the element outright.
//  2. label text      -- el.labels is the DOM's OWN association (both <label for> and wrapping), so we
//     do not reimplement the matching; getElementById/[for] are fallbacks for hosts
//     where .labels is absent, and closest('label') covers an unassociated wrapper.
//  3. name attr / placeholder / textContent -- the prior chain, kept intact for non-field elements.
//
// autocomplete is carried separately rather than folded into the name: it is a W3C-standardized
// statement of what a field IS (given-name, family-name, email...), language-independent, which a
// label on a de/fr/it site is not. Whether example-filing.test sets it is UNMEASURED -- the form needs an
// authenticated session -- so it is an additional signal, never a required one, and its presence in a
// real read_page result is how we find out.
const readPageJS = `(function(){
  var out={url:document.URL,title:document.title,elements:[]};
  document.querySelectorAll('[data-rbt-ref]').forEach(function(el){el.removeAttribute('data-rbt-ref')});
  var sel='a[href],button,input:not([type=hidden]),select,textarea,[role=button],[role=link],[role=checkbox],[role=tab],[role=menuitem],[contenteditable=true],summary';
  var els=document.querySelectorAll(sel),n=0,cap=150;
  for(var i=0;i<els.length&&n<cap;i++){
    var el=els[i];
    if(!el.getClientRects().length)continue;
    var st=getComputedStyle(el);
    if(st.visibility==='hidden'||st.display==='none')continue;
    if(el.disabled)continue;
    var ref='e'+n;el.setAttribute('data-rbt-ref',ref);
    var lbl='';
    // Label resolution applies to FORM CONTROLS only. Running it for every element lets an <a> or
    // <button> nested inside a <label> inherit that label's text: a link inside a consent checkbox's
    // label would be named "I accept the Terms" -- identical to the checkbox, and preempting its own
    // textContent. .labels exists only on labelable elements, which is exactly this set.
    var lblbl=/^(input|select|textarea|meter|output|progress)$/.test(el.tagName.toLowerCase());
    try{
      var lb=el.getAttribute('aria-labelledby');
      if(lb){lb.split(/\s+/).forEach(function(id){var t=document.getElementById(id);if(t)lbl+=' '+(t.textContent||'')})}
      if(lblbl&&!lbl.trim()&&el.labels&&el.labels.length){for(var j=0;j<el.labels.length;j++)lbl+=' '+(el.labels[j].textContent||'')}
      if(lblbl&&!lbl.trim()&&el.id&&window.CSS&&CSS.escape){var ex=document.querySelector('label[for="'+CSS.escape(el.id)+'"]');if(ex)lbl=ex.textContent||''}
      if(lblbl&&!lbl.trim()){var w=el.closest('label');if(w)lbl=w.textContent||''}
    }catch(e){}
    var name=((el.getAttribute('aria-label')||lbl.trim()||el.getAttribute('name')||el.getAttribute('placeholder')||(el.textContent||'').trim()||'')+'').replace(/\s+/g,' ').slice(0,60);
    var href=el.getAttribute('href')||'';
    if(href){try{href=new URL(href,document.baseURI).href}catch(e){}}
    var rec={ref:ref,tag:el.tagName.toLowerCase(),role:el.getAttribute('role')||'',name:name};
    if(el.type)rec.type=el.type;
    var ac=el.getAttribute('autocomplete');if(ac&&ac!=='off')rec.autocomplete=ac;
    if(el.required)rec.required=true;
    if(href)rec.href=href;
    out.elements.push(rec);n++;
  }
  if(els.length>cap)out.more=els.length-cap;
  return out;
})()`

// CurrentURL returns the normalized page the agent is on, or "" if it has not navigated yet. It is the
// actuation ledger's page key: a terminal outcome (a document attached, a form submitted) is a fact about a
// PAGE, not about a session. Uses the same NormalizeURL identity navigation provenance already keys on,
// rather than growing a second normalizer that could drift from it.
func (b *Browser) CurrentURL() string {
	if b.nav == nil {
		return ""
	}
	return b.nav.current()
}

// CurrentRefs returns the live element-ref set from the latest browser_read_page for the current page
// (nil if none read since the last navigation). It is the real, actionable vocabulary the actuation
// tool-call decode is shaped against: constraining a click/type ref to this set makes a fabricated ref
// unrepresentable at generation.
func (b *Browser) CurrentRefs() []string {
	if b.nav == nil {
		return nil
	}
	return b.nav.refs()
}

func (b *Browser) cdpReadPage(ctx context.Context) ActionResult {
	// Wait for the page to actually render before reading it. Page.navigate resolves when
	// navigation STARTS, so without this the read fires at a DOM that has not rendered and returns
	// a shell: title present, text "", elements []. On a JS-rendered site (example-target.test, example-filing.test --
	// both SPAs) that is EVERY read, and an agent handed an empty page has nothing to act on, which
	// ends a run at its first step. The wait lives here rather than in navigate so the contract
	// holds however the agent arrived: navigate, click, or history.
	b.waitForPageSettled(ctx)
	res := b.cdpEvaluate(ctx, readPageJS)
	if res.Success {
		// Every link the agent can now see becomes a legitimate navigation target (read-first contract).
		b.nav.recordFromReadResult(res.Data)
		// The agent now has element refs for this page: arm the selector curb so a later click/type must
		// use a ref, not a fabricated CSS selector.
		b.nav.markReadStamped()
		// ONLY NOW strip the hrefs. They have done their job above (provenance); the model cannot use
		// one, because it acts on a ref. Stripping BEFORE recordFromReadResult would make every link on
		// the page unobserved and browser_navigate would refuse all of them.
		if lean, ok := stripHrefsForModel(res.Data); ok {
			res.Data = lean
		}
	}
	// Report anything the page raised on its own since the last read (auto-answered
	// dialogs, refused downloads). A read is the agent's window onto page state, so this
	// is where those belong -- otherwise a dismissed confirm() is invisible and the agent
	// concludes its click did nothing.
	for _, n := range b.drainNotices() {
		res.Notices = append(res.Notices, n.Kind+": "+n.Detail)
	}
	return res
}

// cdpReadText answers "what does this page say" -- the prose half, split out of read_page so the map
// can be prose-less. An agent that must ingest and reason about page content asks for it deliberately,
// rather than every actuation read carrying the page's narrative in front of its refs.
//
// Settle-waits like read_page: text read off an unhydrated document is a shell, and reporting that as
// the page's content is the same fabricated success in a different costume.
func (b *Browser) cdpReadText(ctx context.Context) ActionResult {
	if b.session == nil {
		return ActionResult{Action: ActionReadText, Error: "no CDP session"}
	}
	b.waitForPageSettled(ctx)
	res := b.cdpEvaluate(ctx, readTextJS)
	res.Action = ActionReadText
	// Deliberately does NOT markReadStamped: reading text hands out no refs, so it must not arm the
	// selector curb, and must not reopen ref-targeted actuation after a click. Reading what a page SAYS
	// is not observing what it can DO.
	return res
}

// elementLookupJS returns a document.querySelector(...) expression targeting a stamped ref
// (preferred, from read_page) or a raw CSS selector (fallback). The ref is validated alnum upstream
// (security.go) so it is safe to interpolate into the attribute selector.
func elementLookupJS(action *BrowserAction) string {
	if action.Ref != "" {
		return fmt.Sprintf(`document.querySelector('[data-rbt-ref=%q]')`, action.Ref)
	}
	return fmt.Sprintf(`document.querySelector(%q)`, action.Selector)
}

// staleRefError is the in-page throw when a ref/selector matches nothing; evalExceptionText turns it
// into a FAILED ActionResult (no fabricated success), telling the agent to re-read for fresh refs.
const staleRefError = `element not found; the ref or selector matched nothing (the page likely changed). Re-run browser_read_page for fresh refs, then retry.`

// selectorCurbError steers the agent off FABRICATED CSS selectors and back to observed refs. It fires
// when the agent authors a `selector` AFTER it has read the page (refs are available): the agent HAS
// real element references and must use one, exactly as the read-first navigation contract refuses a
// fabricated URL. Guessed selectors are the selector-analog of guessed URLs, the recurring failure
// where a local model invents ".search-button" instead of clicking a ref it actually read.
// selectorCurbError steers the agent back to a ref it can SEE. It deliberately names no example ref.
//
// It used to end: `use ... with "ref": "e12"`. Handing a model a concrete ref literal inside a refusal
// is an invitation to copy it, and a copied ref is a fabrication with our fingerprints on it -- the one
// failure this whole curb exists to prevent. (Recorded: the agent used "e12" after a read that armed
// zero refs. Whether it took the literal from this string is NOT established -- e12 is also a
// legitimate ref on any page with 13+ elements -- but a message that supplies one cannot be excluded,
// and it costs nothing to remove.)
//
// It also no longer asserts "you have element refs" unconditionally: this fires only when refs exist,
// so the claim is now true when it is made.
const selectorCurbError = `selector refused: you authored a CSS selector, but browser_read_page gave you element refs for this page. Do NOT guess selectors. Target one of the refs listed in that read result, by its own ref id. If none of them is the element you want, call browser_read_page again for fresh refs -- do not invent a ref id.`

// selectorCurbRefusal returns a curb ActionResult when the action authors a raw selector after the agent
// has read the current page (refs available since the last hard nav), else nil. Keyed on BROWSER
// read-state, not the in-page data-rbt-ref stamps, so it stays armed across the SPA re-renders that wipe
// those stamps exactly when a weak model reaches for a selector. The caller sets Action.
func (b *Browser) selectorCurbRefusal(action *BrowserAction) *ActionResult {
	if b.nav == nil || action.Ref != "" || action.Selector == "" || !b.nav.hasReadStamped() {
		return nil
	}
	// The curb arms on the agent HAVING REFS, not on a read having happened. A shell read (rendered
	// nothing: "elements":[]) marks the page read while arming zero refs, and keying on the stamp alone
	// refused the selector there -- while enforceGroundedActuationRef, which disarms on len(refs)==0,
	// accepted ANY ref. That left one legal move and it was the dishonest one. Recorded, both after
	// shell reads: browser_type{"ref":"e16"} -> "Entered text into ref e16." (a ref the page never
	// handed out, accepted); browser_type{"selector":"#search-input-box"} -> refused. We shaped the
	// agent into fabricating by refusing its only truthful alternative.
	//
	// This is the contract browser_ref_constraint.go already states: with no live ref set, a CSS
	// selector remains the agent's only lever until it reads the page. The curb keyed on the wrong fact.
	if len(b.nav.refs()) == 0 {
		return nil
	}
	return &ActionResult{Error: selectorCurbError}
}

func (b *Browser) cdpClick(ctx context.Context, action *BrowserAction) ActionResult {
	if r := b.selectorCurbRefusal(action); r != nil {
		r.Action = ActionClick
		return *r
	}
	if r := b.nav.staleRefCurbRefusal(action); r != nil {
		r.Action = ActionClick
		return *r
	}
	res := b.trustedClick(ctx, action)
	res = b.recoverStaleRef(ctx, res)
	// A click that LANDED may have changed the page, so every ref the agent holds now describes a page
	// it has not looked at. Close the gate until it reads again. Gated on Success so a refused or
	// stale click -- which changed nothing -- does not cost a needless re-read.
	// (Following a window the click opened is handled centrally in Execute, for every
	// window-opening action rather than clicks alone.)
	if res.Success {
		b.nav.markActuated()
	}
	return res
}

func (b *Browser) cdpType(ctx context.Context, action *BrowserAction) ActionResult {
	if r := b.selectorCurbRefusal(action); r != nil {
		r.Action = ActionType
		return *r
	}
	if r := b.nav.staleRefCurbRefusal(action); r != nil {
		r.Action = ActionType
		return *r
	}
	res := b.cdpEvaluate(ctx, cdpTypeScript(action))
	res.Action = ActionType
	return b.recoverStaleRef(ctx, res)
}

// staleRefRecoveryError is returned (with the fresh page read attached) when a click/type targeted a
// ref that had gone stale. It tells the agent to re-target a CURRENT ref from the attached read in its
// next action, instead of spending a whole browser_read_page turn re-reading first.
const staleRefRecoveryError = `target ref was stale (the page changed); the page has been re-read for you. Re-issue the action with a CURRENT ref from the elements below. Do not repeat the stale ref.`

// recoverStaleRef turns a stale-ref failure into a single-turn recovery: it re-reads the page and hands
// the fresh element refs back WITH the failure, so the agent re-targets a current ref on its next action
// rather than churning read -> act -> stale -> re-read -> act. That read/act/re-read cycle is the
// dominant iteration multiplier on a re-rendering SPA, and cutting it keeps the run short, which is what
// keeps the context bounded. A non-stale failure (or a re-read that itself fails) is returned unchanged.
func (b *Browser) recoverStaleRef(ctx context.Context, res ActionResult) ActionResult {
	if res.Success || !strings.Contains(res.Error, "element not found") {
		return res
	}
	read := b.cdpReadPage(ctx)
	if !read.Success {
		return res
	}
	return ActionResult{Action: res.Action, Success: false, Error: staleRefRecoveryError, Data: read.Data}
}

// cdpTypeScript builds the in-page script that sets a field's value and fires the events a real user
// edit would.
//
// action.Text is interpolated for actuation ONLY; the function returns true (never the value), and the
// not-found error never includes it, so a resolved identity/credential value cannot leak.
//
// Framework-controlled inputs (React/Vue/Angular) track their value on the ELEMENT INSTANCE and ignore
// a plain `el.value = x`, so a naive assignment "succeeds" at the DOM level but the app never registers
// the value: the form then submits empty and the agent loops (RCA: example-target.test search submitted with an
// empty term after browser_type reported success). Set the value through the native PROTOTYPE setter,
// which frameworks do not override, then fire input AND change so their listeners pick it up.
// focus()/blur() bracket the edit like a real user so on-focus/on-blur validators fire.
func cdpTypeScript(action *BrowserAction) string {
	return fmt.Sprintf(`(function(){
  var el=%s;
  if(!el)throw new Error(%q);
  var v=%q;
  // REFUSE a target that cannot hold typed text. Without this the else-branch below assigns
  // el.value on ANY element -- on a div or an <a> that silently creates a meaningless expando
  // property, dispatches input/change/blur that nothing listens to, and returns true. The tool then
  // reports SUCCESS for text that went nowhere.
  //
  // That is not hypothetical: on a real run the agent clicked Apply, did not re-read, and typed the
  // operator's first name into a <div> avatar, his last name into a "Browse listings" nav link, and his
  // full name into a "Skip to content" button -- three successes, an entirely fictional form fill,
  // after which it reported the submission completed. browser_set_file_input already refuses a
  // non-file-input ("Node is not a file input element"); typing had no such check, so the one tool
  // that could not verify its target was the one the agent leaned on most.
  var tag=(el.tagName||'').toLowerCase();
  var typeable=(tag==='input'||tag==='textarea'||tag==='select'||el.isContentEditable===true);
  if(tag==='input'){
    var it=(el.getAttribute('type')||'text').toLowerCase();
    if(it==='file'||it==='hidden'||it==='submit'||it==='button'||it==='reset'||it==='image'||it==='checkbox'||it==='radio'){typeable=false;}
  }
  if(!typeable){
    var label=el.getAttribute('name')||el.getAttribute('aria-label')||(el.textContent||'').trim().slice(0,40);
    throw new Error('target is a <'+tag+'>'+(label?' ("'+label+'")':'')+', not a text input: typing into it would do nothing. Re-run browser_read_page and target an input, textarea, select, or contenteditable element.');
  }
  el.focus();
  var proto=Object.getPrototypeOf(el);
  var desc=proto?Object.getOwnPropertyDescriptor(proto,'value'):null;
  if(desc&&desc.set){desc.set.call(el,v);}else{el.value=v;}
  el.dispatchEvent(new Event('input',{bubbles:true}));
  el.dispatchEvent(new Event('change',{bubbles:true}));
  el.dispatchEvent(new Event('blur',{bubbles:true}));
  // Ask the ACTED ELEMENT whether the page accepted the value. Landing text in the right element is
  // not the same as the page ACCEPTING it, and only the second means the form was filled.
  //
  // The failure this closes: an agent typed a job title into the DATE field of a government
  // follow-up-record form. The element was a text input, so every check we had passed and we reported
  // success; the page meanwhile showed "Datumsformat ungültig" and refused to submit. The verdict
  // was already in the DOM after this very blur -- nothing read it.
  //
  // Measured on that live form, which decided the shape (do not "simplify" this without re-measuring):
  //   * aria-invalid: ZERO on the whole document. It is a real convention that this form ignores, so
  //     it cannot be the only signal -- but it is kept, for the forms that do set it.
  //   * checkValidity(): TRUE for a job title, because the field is <input type="text"> and its
  //     validation is the framework's, not HTML5's. Useless here.
  //   * PAGE-LEVEL counts (26 [role=alert], 15 :invalid, 13 .ng-invalid) cannot be attributed to the
  //     field just acted on -- the empty required fields are in those counts. Field-scoped only.
  //   * aria-describedby is the REASON, never the signal: a PRISTINE field carries a non-empty
  //     describedby too, holding a HINT ("Start typing and choose a term from the list."). Reading
  //     non-empty describedby as failure would reject clean fields.
  //   * an invalid class WITH a touched/dirty marker is what actually discriminates: the rejected
  //     field read "ng-invalid ng-dirty ng-touched"; a valid touched one read "ng-valid ng-dirty
  //     ng-touched"; a pristine one carried neither. The blur above is what makes it touched.
  var cls=' '+(el.className||'')+' ';
  var invalidClass=/\s(ng-invalid|is-invalid|has-error|invalid|error)(\s|-)/.test(cls);
  var touched=/\s(ng-touched|ng-dirty|touched|dirty)(\s|-)/.test(cls);
  var rejected=(el.getAttribute('aria-invalid')==='true')||(invalidClass&&touched);
  if(rejected){
    var why='';
    var ids=(el.getAttribute('aria-describedby')||'').split(/\s+/);
    for(var i=0;i<ids.length;i++){
      if(!ids[i])continue;
      var d=document.getElementById(ids[i]);
      if(d){var s=(d.textContent||'').trim(); if(s){why=s;break;}}
    }
    throw new Error('the page REJECTED this value'+(why?': '+why:'')+'. The text is in the field and the field is invalid, so the form is NOT filled. Read the page and enter a value this field accepts.');
  }
  return true;
})()`, elementLookupJS(action), staleRefError, action.Text)
}

// cdpSetFileInput sets files on a file <input> matched by ref (preferred) or selector. It resolves
// the element to a live objectId (Runtime.evaluate) and hands it to DOM.setFileInputFiles — a
// privileged CDP op that page JavaScript cannot perform (browsers block setting input.files), which
// is why a dedicated tool is needed for résumé/document uploads that would else require a dialog.
func (b *Browser) cdpSetFileInput(ctx context.Context, action *BrowserAction) ActionResult {
	if b.session == nil {
		return ActionResult{Action: ActionSetFileInput, Error: "no CDP session"}
	}
	// Ref-targeted like click/type, and on the same recorded turn: 14:32:17, right after the identity
	// fields went onto e34..e41, the agent attached the document by a ref from the same unobserved page.
	if r := b.nav.staleRefCurbRefusal(action); r != nil {
		r.Action = ActionSetFileInput
		return *r
	}
	evalRes, err := b.session.SendCommand(ctx, "Runtime.evaluate", map[string]any{
		"expression":    elementLookupJS(action),
		"returnByValue": false,
	})
	if err != nil {
		return ActionResult{Action: ActionSetFileInput, Error: err.Error()}
	}
	var ev struct {
		Result struct {
			ObjectID string `json:"objectId"`
		} `json:"result"`
	}
	if e := json.Unmarshal(evalRes, &ev); e != nil || ev.Result.ObjectID == "" {
		return ActionResult{Action: ActionSetFileInput, Error: "file input element not found; re-run browser_read_page for fresh refs"}
	}
	if _, err := b.session.SendCommand(ctx, "DOM.setFileInputFiles", map[string]any{
		"files":    action.Files,
		"objectId": ev.Result.ObjectID,
	}); err != nil {
		return ActionResult{Action: ActionSetFileInput, Error: err.Error()}
	}
	return ActionResult{Action: ActionSetFileInput, Success: true}
}

func (b *Browser) cdpGetCookies(ctx context.Context) ActionResult {
	if b.session == nil {
		return ActionResult{Action: ActionGetCookies, Error: "no CDP session"}
	}
	result, err := b.session.SendCommand(ctx, "Network.getCookies", nil)
	if err != nil {
		return ActionResult{Action: ActionGetCookies, Error: err.Error()}
	}
	return ActionResult{Action: ActionGetCookies, Success: true, Data: result}
}

func (b *Browser) cdpSimpleCommand(ctx context.Context, method string, kind ActionKind) ActionResult {
	if b.session == nil {
		return ActionResult{Action: kind, Error: "no CDP session"}
	}
	_, err := b.session.SendCommand(ctx, method, nil)
	if err != nil {
		return ActionResult{Action: kind, Error: err.Error()}
	}
	return ActionResult{Action: kind, Success: true}
}

// ListTargets returns all CDP targets (tabs).
func (b *Browser) ListTargets() ([]PageInfo, error) {
	resp, err := b.httpGet(b.cdpURL("/json/list"))
	if err != nil {
		return nil, fmt.Errorf("browser: list targets: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	var targets []struct {
		ID    string `json:"id"`
		URL   string `json:"url"`
		Title string `json:"title"`
		Type  string `json:"type"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&targets); err != nil {
		return nil, err
	}

	var pages []PageInfo
	for _, t := range targets {
		if t.Type == "page" {
			pages = append(pages, PageInfo{ID: t.ID, URL: t.URL, Title: t.Title})
		}
	}
	return pages, nil
}
