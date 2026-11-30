package figma

// File is a file's outline: its pages and, under each, the top-level nodes.
type File struct {
	Name          string               `json:"name"`
	EditorType    string               `json:"editorType"`
	LastModified  string               `json:"lastModified"`
	Version       string               `json:"version"`
	Document      Node                 `json:"document"`
	Components    map[string]Component `json:"components"`
	ComponentSets map[string]Component `json:"componentSets"`
	Styles        map[string]Style     `json:"styles"`
}

// Nodes are subtrees of a file, keyed by the requested node id.
type Nodes struct {
	Name         string                `json:"name"`
	EditorType   string                `json:"editorType"`
	LastModified string                `json:"lastModified"`
	Nodes        map[string]*NodeEntry `json:"nodes"`
}

// NodeEntry is one requested subtree with the components and styles it uses.
type NodeEntry struct {
	Document   Node                 `json:"document"`
	Components map[string]Component `json:"components"`
	Styles     map[string]Style     `json:"styles"`
}

// Node holds the fields of a design node that describe how it looks.
type Node struct {
	ID                    string                       `json:"id"`
	Name                  string                       `json:"name"`
	Type                  string                       `json:"type"`
	Visible               *bool                        `json:"visible"`
	Children              []Node                       `json:"children"`
	Bounds                *Rect                        `json:"absoluteBoundingBox"`
	Characters            string                       `json:"characters"`
	Style                 *TypeStyle                   `json:"style"`
	Fills                 []Paint                      `json:"fills"`
	Strokes               []Paint                      `json:"strokes"`
	StrokeWeight          float64                      `json:"strokeWeight"`
	CornerRadius          float64                      `json:"cornerRadius"`
	CornerRadii           []float64                    `json:"rectangleCornerRadii"`
	Opacity               *float64                     `json:"opacity"`
	LayoutMode            string                       `json:"layoutMode"`
	LayoutWrap            string                       `json:"layoutWrap"`
	ItemSpacing           float64                      `json:"itemSpacing"`
	PaddingTop            float64                      `json:"paddingTop"`
	PaddingRight          float64                      `json:"paddingRight"`
	PaddingBottom         float64                      `json:"paddingBottom"`
	PaddingLeft           float64                      `json:"paddingLeft"`
	PrimaryAxisAlignItems string                       `json:"primaryAxisAlignItems"`
	CounterAxisAlignItems string                       `json:"counterAxisAlignItems"`
	SizingHorizontal      string                       `json:"layoutSizingHorizontal"`
	SizingVertical        string                       `json:"layoutSizingVertical"`
	ComponentID           string                       `json:"componentId"`
	ComponentProperties   map[string]ComponentProperty `json:"componentProperties"`
	Styles                map[string]string            `json:"styles"`
	DevStatus             *DevStatus                   `json:"devStatus"`
}

// Rect is a node's bounding box.
type Rect struct {
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

// TypeStyle is a text node's character formatting.
type TypeStyle struct {
	FontFamily          string  `json:"fontFamily"`
	FontWeight          float64 `json:"fontWeight"`
	FontSize            float64 `json:"fontSize"`
	LineHeightPx        float64 `json:"lineHeightPx"`
	LetterSpacing       float64 `json:"letterSpacing"`
	Italic              bool    `json:"italic"`
	TextCase            string  `json:"textCase"`
	TextAlignHorizontal string  `json:"textAlignHorizontal"`
}

// Paint is one fill or stroke layer.
type Paint struct {
	Type    string   `json:"type"`
	Visible *bool    `json:"visible"`
	Opacity *float64 `json:"opacity"`
	Color   *Color   `json:"color"`
}

// Color is an RGBA color with channels from 0 to 1.
type Color struct {
	R float64 `json:"r"`
	G float64 `json:"g"`
	B float64 `json:"b"`
	A float64 `json:"a"`
}

// ComponentProperty is the value an instance gives one property of its component.
type ComponentProperty struct {
	Type  string `json:"type"`
	Value any    `json:"value"`
}

// DevStatus is a node's handoff status.
type DevStatus struct {
	Type string `json:"type"`
}

// Component is a component or component set a file defines or uses.
type Component struct {
	Key         string `json:"key"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// Style is a named fill, text, effect or grid style.
type Style struct {
	Key       string `json:"key"`
	Name      string `json:"name"`
	StyleType string `json:"styleType"`
}

// Comment is a comment or a reply on a file.
type Comment struct {
	ID         string `json:"id"`
	ParentID   string `json:"parent_id"`
	OrderID    string `json:"order_id"`
	User       User   `json:"user"`
	CreatedAt  string `json:"created_at"`
	ResolvedAt string `json:"resolved_at"`
	Message    string `json:"message"`
	ClientMeta *struct {
		NodeID string `json:"node_id"`
	} `json:"client_meta"`
}

// User is the author of a comment.
type User struct {
	Handle string `json:"handle"`
}

// PublishedComponent is a component a file publishes to a team library.
type PublishedComponent struct {
	Name            string     `json:"name"`
	Description     string     `json:"description"`
	NodeID          string     `json:"node_id"`
	ContainingFrame *FrameInfo `json:"containing_frame"`
}

// FrameInfo locates a published component in its file.
type FrameInfo struct {
	Name     string `json:"name"`
	PageName string `json:"pageName"`
}

// PublishedStyle is a style a file publishes to a team library.
type PublishedStyle struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	NodeID      string `json:"node_id"`
	StyleType   string `json:"style_type"`
}

// FolderList is a team's top-level folders or a folder's subfolders, under the team's or parent folder's name.
type FolderList struct {
	Name    string   `json:"name"`
	Folders []Folder `json:"folders"`
}

// Folder holds files and subfolders; Figma called top-level folders projects.
type Folder struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// FolderFiles is a folder and the files directly in it.
type FolderFiles struct {
	Name  string       `json:"name"`
	Files []FolderFile `json:"files"`
}

// FolderFile is a file in a folder.
type FolderFile struct {
	Key          string `json:"key"`
	Name         string `json:"name"`
	LastModified string `json:"last_modified"`
}
