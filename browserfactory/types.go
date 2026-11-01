package browserfactory

import (
	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"
)

type BrowserClient interface {
	GetBrowser() (*rod.Browser, error)
	ScreenshotForLLM(*rod.Page, string) (string, []*TaggedAccessibilityNode, []*TaggedFileInputNode, error)
	OpenPageNewTab(browser *rod.Browser, url string) *rod.Page
}

type TaggedAccessibilityNode struct {
	Node        *proto.AccessibilityAXNode
	Element     *rod.Element
	Bounds      *proto.DOMRect
	Index       int
	Description string
	Value       *string
	Required    *bool
	Role        string
	Checked     *string
	Selector    string
}

type TaggedFileInputNode struct {
	Index    int
	HTML     string
	Label    *string
	Value    *string
	Element  *rod.Element
	Selector string
}

type SerializableTaggedFileInputNode struct {
	Index    int
	HTML     string
	Label    *string
	Value    *string
	Selector string `json:"selector,omitempty"`
}

func (t *TaggedFileInputNode) ToSerializable() SerializableTaggedFileInputNode {
	return SerializableTaggedFileInputNode{
		Index:    t.Index,
		HTML:     t.HTML,
		Label:    t.Label,
		Value:    t.Value,
		Selector: t.Selector,
	}
}

// SerializableTaggedNode is a JSON-serializable version of TaggedAccessibilityNode
// Used to pass tagged nodes between Temporal activities
type SerializableTaggedNode struct {
	Index       int     `json:"index"`
	Description string  `json:"description"`
	X           float64 `json:"x"`
	Y           float64 `json:"y"`
	Width       float64 `json:"width"`
	Height      float64 `json:"height"`
	Role        string  `json:"role"`
	Value       *string `json:"value"`
	Required    *bool   `json:"required"`
	Checked     *string `json:"checked"`
	Selector    string  `json:"selector,omitempty"`
}

// ToSerializable converts TaggedAccessibilityNode to SerializableTaggedNode
func (t *TaggedAccessibilityNode) ToSerializable() SerializableTaggedNode {
	return SerializableTaggedNode{
		Index:       t.Index,
		Description: t.Description,
		X:           t.Bounds.X,
		Y:           t.Bounds.Y,
		Width:       t.Bounds.Width,
		Height:      t.Bounds.Height,
		Role:        t.Role,
		Value:       t.Value,
		Required:    t.Required,
		Checked:     t.Checked,
		Selector:    t.Selector,
	}
}
