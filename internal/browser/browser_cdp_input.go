// Code organization: text and file INPUT actuation (browser_type, browser_set_file_input),
// split from browser_cdp_commands.go (~500-line cap). Filling a field and attaching a
// document are one responsibility: getting operator data into a page safely.
package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

func cdpTypeScript(action *BrowserAction) string {
	return fmt.Sprintf(`(function(){
  %s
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
    if(it==='file'){
      var flabel=el.getAttribute('name')||el.getAttribute('aria-label')||'';
      throw new Error('target is a file input (<input type="file">'+(flabel?' "'+flabel+'"':'')+'): browser_type cannot attach files. Use browser_set_file_input with this ref and files=[...] instead.');
    }
    if(it==='hidden'||it==='submit'||it==='button'||it==='reset'||it==='image'||it==='checkbox'||it==='radio'){typeable=false;}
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
  // The failure this closes: an agent typed a listing title into the DATE field of an official
  // follow-up-record form. The element was a text input, so every check we had passed and we reported
  // success; the page meanwhile showed "Datumsformat ungültig" and refused to submit. The verdict
  // was already in the DOM after this very blur -- nothing read it.
  //
  // Measured on that live form, which decided the shape (do not "simplify" this without re-measuring):
  //   * aria-invalid: ZERO on the whole document. It is a real convention that this form ignores, so
  //     it cannot be the only signal -- but it is kept, for the forms that do set it.
  //   * checkValidity(): TRUE for a listing title, because the field is <input type="text"> and its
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
})()`, originAssertionJS(action), elementLookupJS(action), staleRefError, action.Text)
}

// cdpSetFileInput sets files on a file <input> matched by ref (preferred) or selector. It resolves
// the element to a live objectId (Runtime.evaluate) and hands it to DOM.setFileInputFiles — a
// privileged CDP op that page JavaScript cannot perform (browsers block setting input.files), which
// is why a dedicated tool is needed for résumé/document uploads that would else require a dialog.
func (b *Browser) cdpSetFileInput(ctx context.Context, action *BrowserAction) ActionResult {
	if b.session == nil {
		return ActionResult{Action: ActionSetFileInput, Error: errNoCDPSession}
	}
	// Ref-targeted like click/type, and on the same recorded turn: 14:32:17, right after the identity
	// fields went onto e34..e41, the agent attached the document by a ref from the same unobserved page.
	if r := b.nav.staleRefCurbRefusal(action); r != nil {
		r.Action = ActionSetFileInput
		return *r
	}
	evalRes, err := b.session.SendCommand(ctx, "Runtime.evaluate", map[string]any{
		cdpParamExpression:    elementLookupJS(action),
		cdpParamReturnByValue: false,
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

// originAssertionJS returns the in-page guard that refuses the write unless the document's
// OWN location.origin matches what the caller expects, or empty when no origin was asserted.
//
// It runs inside the same evaluation as the write, which is the whole point: a check the Go
// side performs first can be invalidated by a page-initiated navigation before the value
// lands, and this tree has no navigation-event subscription to notice one.
//
// It compares location.origin, the browser's own normalised scheme://host[:port]. That is
// deliberately not a string the page can influence: userinfo, path, query, fragment and
// case are already normalised away by the browser, so a lookalike URL cannot satisfy it.
func originAssertionJS(action *BrowserAction) string {
	want := strings.ToLower(strings.TrimSpace(action.ExpectOrigin))
	if want == "" {
		return ""
	}
	return fmt.Sprintf(`var __want=%q;
  var __got=(location.origin||'').toLowerCase();
  if(__got!==__want)throw new Error('REFUSED: this page is '+__got+', not the origin this value is authorized for ('+__want+'). The page navigated after it was read; nothing was typed.');`, want)
}
