package main

// The sidebar's History: every request's sends of this session, newest first, under the
// environments. A row opens that send in a tab of its own (a doc view), with the parts the
// Response view has; the Response view keeps showing the latest.

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/flint-editor/extension-protocol/go/flintext"
)

const (
	maxAllHistory   = 50
	featureFormTabs = "form-tabs" // a form's field type tabs
)

// histTab is a past send open in a tab.
type histTab struct {
	x    *exchange
	part string
}

// historyNodes are the History's rows.
func (a *app) historyNodes() []*flintext.Node {
	var out []*flintext.Node
	for _, x := range a.all {
		method := ""
		if x.shown != nil {
			method = x.shown.Method
		}
		switch x.kind {
		case KindGraphQL:
			method = "GQL"
		case KindGRPC:
			method = "gRPC"
		}
		status, color := "", flintext.ViewSuccess
		if x.resp != nil {
			status, _, _ = strings.Cut(x.resp.Status, " ")
			if x.resp.Code >= 400 || x.err != nil {
				color = flintext.ViewError
			}
		}
		desc := strings.TrimSpace(fmt.Sprintf("%s · %s · %s", status, x.resp.At.Format("15:04"), took(x.resp.Took)))
		n := flintext.NewNode("h:"+strconv.Itoa(x.id), strings.TrimSpace(method+" "+x.name)).Desc(desc).
			Icon("dot", color).Tip("Open this response in a tab").Command("open_history", []byte(strconv.Itoa(x.id)))
		out = append(out, n)
	}
	return out
}

// openHistory opens the send in a tab, or says so when it is no longer kept.
func (a *app) openHistory(id int) {
	for _, x := range a.all {
		if x.id != id {
			continue
		}
		view, err := a.ext.TabView("doc", x.name+" · "+x.resp.At.Format("15:04:05"))
		if err != nil {
			a.fail("Cannot open a tab for the response: " + err.Error())
			return
		}
		h := &histTab{x: x, part: "body"}
		a.histTabs[view] = h
		a.showHistTab(view, h)
		return
	}
	a.ext.Toast("That response is no longer in the history")
}

func (a *app) showHistTab(view flintext.View, h *histTab) {
	p := flintext.NewPatch()
	p.Doc(render(h.x, h.part, nil))
	if _, err := a.ext.PatchView(view, p); err != nil {
		a.ext.Logf("history: %v", err)
	}
}

func (a *app) histEvent(view flintext.View, h *histTab, ev flintext.RetainedEvent) {
	switch ev.Kind {
	case "closed":
		delete(a.histTabs, view)
	case "link":
		if target, ok := strings.CutPrefix(string(ev.Body), "api:"); ok && !strings.HasPrefix(target, "history") {
			h.part = target
			a.showHistTab(view, h)
		}
	}
}
