//go:build linux && !android

// Package linuxtray shows a StatusNotifierItem (the "app indicator" used by
// KDE Plasma, COSMIC and GNOME with the AppIndicator extension) with a
// com.canonical.dbusmenu menu. It talks to the session bus directly, so it
// needs no GTK or libappindicator.
package linuxtray

import (
	_ "embed"
	"errors"
	"fmt"
	"image"
	"os"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/introspect"
	"github.com/godbus/dbus/v5/prop"
)

const (
	itemPath      = "/StatusNotifierItem"
	menuPath      = "/MenuBar"
	itemIface     = "org.kde.StatusNotifierItem"
	menuIface     = "com.canonical.dbusmenu"
	watcherName   = "org.kde.StatusNotifierWatcher"
	watcherPath   = "/StatusNotifierWatcher"
	watcherIface  = "org.kde.StatusNotifierWatcher"
	StatusActive  = "Active"
	StatusPassive = "Passive"
	StatusAttend  = "NeedsAttention"
)

//go:embed covey.png
var iconPNG []byte

// Item is one menu entry. A nil OnClick on an entry without children makes
// it a disabled label.
type Item struct {
	Label     string
	Disabled  bool
	Separator bool
	// Check makes the entry a checkbox showing Checked.
	Check    bool
	Checked  bool
	Icon     string
	OnClick  func()
	Children []*Item
}

// Separator is a menu divider.
func Separator() *Item { return &Item{Separator: true} }

// Tray is a registered indicator.
type Tray struct {
	conn     *dbus.Conn
	name     string
	props    *prop.Properties
	mu       sync.Mutex
	items    map[int32]*Item
	ids      map[*Item]int32
	root     []*Item
	revision uint32
	nextID   int32
	// OnActivate runs on a primary click where the host sends one.
	OnActivate func()
	// OnMenuOpen runs when the host is about to show the menu.
	OnMenuOpen func()

	// The plain and badged icons, swapped while the tray blinks for attention.
	iconName, attentionName string
	icons, attentionIcons   []pixmap
	blinkStop               chan struct{}
}

type pixmap struct {
	W, H int32
	Data []byte
}

type tooltip struct {
	Icon   string
	Pixmap []pixmap
	Title  string
	Text   string
}

// Watcher reports whether a StatusNotifierWatcher (an indicator host) runs
// on the session bus.
func Watcher(conn *dbus.Conn) bool {
	var owned bool
	err := conn.BusObject().Call("org.freedesktop.DBus.NameHasOwner", 0, watcherName).Store(&owned)
	return err == nil && owned
}

// New exports the indicator on conn and registers it with the watcher when
// one is running; Run keeps it registered.
func New(conn *dbus.Conn, id, title string) (*Tray, error) {
	t := &Tray{
		conn:   conn,
		name:   fmt.Sprintf("org.kde.StatusNotifierItem-%d-1", os.Getpid()),
		items:  map[int32]*Item{},
		ids:    map[*Item]int32{},
		nextID: 1,
	}
	reply, err := conn.RequestName(t.name, dbus.NameFlagDoNotQueue)
	if err != nil {
		return nil, err
	}
	if reply != dbus.RequestNameReplyPrimaryOwner {
		return nil, errors.New("the indicator bus name is taken")
	}
	icons := iconPixmaps(false)
	attention := iconPixmaps(true)
	themePath, iconName, attentionName := installSymbolicIcons(), SymbolicIcon, SymbolicAttentionIcon
	if themePath == "" {
		iconName, attentionName = "", ""
	}
	t.iconName, t.attentionName, t.icons, t.attentionIcons = iconName, attentionName, icons, attention
	itemProps := map[string]*prop.Prop{
		"Category":            {Value: "Communications", Emit: prop.EmitConst},
		"Id":                  {Value: id, Emit: prop.EmitConst},
		"Title":               {Value: title, Emit: prop.EmitTrue},
		"Status":              {Value: StatusActive, Emit: prop.EmitTrue},
		"WindowId":            {Value: int32(0), Emit: prop.EmitConst},
		"IconThemePath":       {Value: themePath, Emit: prop.EmitConst},
		"IconName":            {Value: iconName, Emit: prop.EmitFalse},
		"IconPixmap":          {Value: icons, Emit: prop.EmitFalse},
		"OverlayIconName":     {Value: "", Emit: prop.EmitConst},
		"OverlayIconPixmap":   {Value: []pixmap{}, Emit: prop.EmitConst},
		"AttentionIconName":   {Value: attentionName, Emit: prop.EmitConst},
		"AttentionIconPixmap": {Value: attention, Emit: prop.EmitConst},
		"AttentionMovieName":  {Value: "", Emit: prop.EmitConst},
		"ToolTip":             {Value: tooltip{Pixmap: []pixmap{}, Title: title}, Emit: prop.EmitTrue},
		"ItemIsMenu":          {Value: false, Emit: prop.EmitConst},
		"Menu":                {Value: dbus.ObjectPath(menuPath), Emit: prop.EmitConst},
	}
	menuProps := map[string]*prop.Prop{
		"Version":       {Value: uint32(3), Emit: prop.EmitConst},
		"TextDirection": {Value: "ltr", Emit: prop.EmitConst},
		"Status":        {Value: "normal", Emit: prop.EmitConst},
		"IconThemePath": {Value: []string{}, Emit: prop.EmitConst},
	}
	if err := conn.Export((*itemObject)(t), itemPath, itemIface); err != nil {
		return nil, err
	}
	if err := conn.Export((*menuObject)(t), menuPath, menuIface); err != nil {
		return nil, err
	}
	t.props, err = prop.Export(conn, itemPath, prop.Map{itemIface: itemProps})
	if err != nil {
		return nil, err
	}
	menuPropsExport, err := prop.Export(conn, menuPath, prop.Map{menuIface: menuProps})
	if err != nil {
		return nil, err
	}
	if err := conn.Export(introspect.NewIntrospectable(&introspect.Node{
		Name: itemPath,
		Interfaces: []introspect.Interface{
			introspect.IntrospectData, prop.IntrospectData,
			{Name: itemIface, Methods: introspect.Methods((*itemObject)(t)), Properties: t.props.Introspection(itemIface), Signals: itemSignals},
		},
	}), itemPath, "org.freedesktop.DBus.Introspectable"); err != nil {
		return nil, err
	}
	if err := conn.Export(introspect.NewIntrospectable(&introspect.Node{
		Name: menuPath,
		Interfaces: []introspect.Interface{
			introspect.IntrospectData, prop.IntrospectData,
			{Name: menuIface, Methods: introspect.Methods((*menuObject)(t)), Properties: menuPropsExport.Introspection(menuIface), Signals: menuSignals},
		},
	}), menuPath, "org.freedesktop.DBus.Introspectable"); err != nil {
		return nil, err
	}
	return t, nil
}

var itemSignals = []introspect.Signal{
	{Name: "NewTitle"}, {Name: "NewIcon"}, {Name: "NewAttentionIcon"}, {Name: "NewOverlayIcon"}, {Name: "NewToolTip"},
	{Name: "NewStatus", Args: []introspect.Arg{{Name: "status", Type: "s"}}},
}

var menuSignals = []introspect.Signal{
	{Name: "ItemsPropertiesUpdated", Args: []introspect.Arg{{Name: "updatedProps", Type: "a(ia{sv})"}, {Name: "removedProps", Type: "a(ias)"}}},
	{Name: "LayoutUpdated", Args: []introspect.Arg{{Name: "revision", Type: "u"}, {Name: "parent", Type: "i"}}},
	{Name: "ItemActivationRequested", Args: []introspect.Arg{{Name: "id", Type: "i"}, {Name: "timestamp", Type: "u"}}},
}

// Register announces the indicator to the running watcher.
func (t *Tray) Register() error {
	return t.conn.Object(watcherName, watcherPath).Call(watcherIface+".RegisterStatusNotifierItem", 0, t.name).Err
}

// Run registers the indicator and registers it again whenever an indicator
// host (re)starts, until stop is closed.
func (t *Tray) Run(stop <-chan struct{}) error {
	if err := t.conn.AddMatchSignal(
		dbus.WithMatchInterface("org.freedesktop.DBus"),
		dbus.WithMatchMember("NameOwnerChanged"),
		dbus.WithMatchArg(0, watcherName),
	); err != nil {
		return err
	}
	signals := make(chan *dbus.Signal, 8)
	t.conn.Signal(signals)
	defer t.conn.RemoveSignal(signals)
	if Watcher(t.conn) {
		_ = t.Register()
	}
	for {
		select {
		case <-stop:
			return nil
		case sig, ok := <-signals:
			if !ok {
				return errors.New("the session bus closed")
			}
			if sig.Name == "org.freedesktop.DBus.NameOwnerChanged" && len(sig.Body) == 3 {
				if owner, _ := sig.Body[2].(string); owner != "" {
					_ = t.Register()
				}
			}
		}
	}
}

// SetStatus switches between Active, Passive and NeedsAttention.
func (t *Tray) SetStatus(status string) {
	if cur, _ := t.props.GetMust(itemIface, "Status").(string); cur == status {
		return
	}
	t.props.SetMust(itemIface, "Status", status)
	_ = t.conn.Emit(itemPath, itemIface+".NewStatus", status)
}

// SetAttention marks the indicator as needing the owner: NeedsAttention, and the icon itself
// switches between the plain and the badged mark for blink, then keeps the badge, so hosts
// that ignore the attention status still show it. Off restores the plain icon.
func (t *Tray) SetAttention(on bool, blink time.Duration) {
	t.mu.Lock()
	if t.blinkStop != nil {
		close(t.blinkStop)
		t.blinkStop = nil
	}
	var stop chan struct{}
	if on && blink > 0 {
		stop = make(chan struct{})
		t.blinkStop = stop
	}
	if !on {
		t.SetStatus(StatusActive)
		t.showIcon(false)
		t.mu.Unlock()
		return
	}
	t.SetStatus(StatusAttend)
	t.showIcon(true)
	t.mu.Unlock()
	if stop == nil {
		return
	}
	go func() {
		tick := time.NewTicker(600 * time.Millisecond)
		defer tick.Stop()
		end := time.After(blink)
		badge := true
		for {
			select {
			case <-stop:
				return
			case <-end:
				t.mu.Lock()
				if t.blinkStop == stop {
					t.showIcon(true)
				}
				t.mu.Unlock()
				return
			case <-tick.C:
				badge = !badge
				t.mu.Lock()
				if t.blinkStop == stop {
					t.showIcon(badge)
				}
				t.mu.Unlock()
			}
		}
	}()
}

func (t *Tray) showIcon(attention bool) {
	name, pix := t.iconName, t.icons
	if attention {
		name, pix = t.attentionName, t.attentionIcons
	}
	t.props.SetMust(itemIface, "IconName", name)
	t.props.SetMust(itemIface, "IconPixmap", pix)
	_ = t.conn.Emit(itemPath, itemIface+".NewIcon")
}

// SetToolTip sets the hover text.
func (t *Tray) SetToolTip(title, text string) {
	cur, _ := t.props.GetMust(itemIface, "ToolTip").(tooltip)
	if cur.Title == title && cur.Text == text {
		return
	}
	t.props.SetMust(itemIface, "ToolTip", tooltip{Pixmap: []pixmap{}, Title: title, Text: text})
	_ = t.conn.Emit(itemPath, itemIface+".NewToolTip")
}

// SetMenu replaces the whole menu.
func (t *Tray) SetMenu(items []*Item) {
	t.mu.Lock()
	t.root = items
	t.items = map[int32]*Item{}
	t.ids = map[*Item]int32{}
	var walk func([]*Item)
	walk = func(list []*Item) {
		for _, it := range list {
			id := t.nextID
			t.nextID++
			t.items[id] = it
			t.ids[it] = id
			walk(it.Children)
		}
	}
	walk(items)
	t.revision++
	rev := t.revision
	t.mu.Unlock()
	_ = t.conn.Emit(menuPath, menuIface+".LayoutUpdated", rev, int32(0))
}

// Close releases the bus name.
func (t *Tray) Close() {
	_, _ = t.conn.ReleaseName(t.name)
}

type layout struct {
	ID       int32
	Props    map[string]dbus.Variant
	Children []dbus.Variant
}

func (t *Tray) itemProps(it *Item) map[string]dbus.Variant {
	if it == nil {
		return map[string]dbus.Variant{"children-display": dbus.MakeVariant("submenu")}
	}
	if it.Separator {
		return map[string]dbus.Variant{"type": dbus.MakeVariant("separator")}
	}
	p := map[string]dbus.Variant{
		"label":   dbus.MakeVariant(it.Label),
		"enabled": dbus.MakeVariant(!it.Disabled && (it.OnClick != nil || len(it.Children) > 0)),
		"visible": dbus.MakeVariant(true),
	}
	if it.Icon != "" {
		p["icon-name"] = dbus.MakeVariant(it.Icon)
	}
	if it.Check {
		state := int32(0)
		if it.Checked {
			state = 1
		}
		p["toggle-type"] = dbus.MakeVariant("checkmark")
		p["toggle-state"] = dbus.MakeVariant(state)
	}
	if len(it.Children) > 0 {
		p["children-display"] = dbus.MakeVariant("submenu")
	}
	return p
}

func (t *Tray) layoutOf(id int32, it *Item, depth int32) layout {
	l := layout{ID: id, Props: t.itemProps(it), Children: []dbus.Variant{}}
	children := t.root
	if it != nil {
		children = it.Children
	}
	if depth == 0 {
		return l
	}
	for _, child := range children {
		l.Children = append(l.Children, dbus.MakeVariant(t.layoutOf(t.ids[child], child, depth-1)))
	}
	return l
}

type itemObject Tray

func (o *itemObject) Activate(x, y int32) *dbus.Error {
	if f := (*Tray)(o).OnActivate; f != nil {
		go f()
	}
	return nil
}

func (o *itemObject) SecondaryActivate(x, y int32) *dbus.Error { return o.Activate(x, y) }
func (o *itemObject) ContextMenu(x, y int32) *dbus.Error       { return nil }
func (o *itemObject) Scroll(delta int32, orientation string) *dbus.Error {
	return nil
}

type menuObject Tray

func (o *menuObject) GetLayout(parentID, depth int32, names []string) (uint32, layout, *dbus.Error) {
	t := (*Tray)(o)
	t.mu.Lock()
	defer t.mu.Unlock()
	var it *Item
	if parentID != 0 {
		var ok bool
		if it, ok = t.items[parentID]; !ok {
			return 0, layout{}, dbus.MakeFailedError(fmt.Errorf("no menu item %d", parentID))
		}
	}
	return t.revision, t.layoutOf(parentID, it, depth), nil
}

type groupProps struct {
	ID    int32
	Props map[string]dbus.Variant
}

func (o *menuObject) GetGroupProperties(ids []int32, names []string) ([]groupProps, *dbus.Error) {
	t := (*Tray)(o)
	t.mu.Lock()
	defer t.mu.Unlock()
	out := []groupProps{}
	for _, id := range ids {
		if id == 0 {
			out = append(out, groupProps{0, t.itemProps(nil)})
		} else if it, ok := t.items[id]; ok {
			out = append(out, groupProps{id, t.itemProps(it)})
		}
	}
	return out, nil
}

func (o *menuObject) GetProperty(id int32, name string) (dbus.Variant, *dbus.Error) {
	t := (*Tray)(o)
	t.mu.Lock()
	defer t.mu.Unlock()
	var props map[string]dbus.Variant
	if id == 0 {
		props = t.itemProps(nil)
	} else if it, ok := t.items[id]; ok {
		props = t.itemProps(it)
	}
	if v, ok := props[name]; ok {
		return v, nil
	}
	return dbus.Variant{}, dbus.MakeFailedError(fmt.Errorf("no property %s on %d", name, id))
}

func (o *menuObject) Event(id int32, event string, data dbus.Variant, timestamp uint32) *dbus.Error {
	t := (*Tray)(o)
	if event == "opened" && id == 0 {
		if f := t.OnMenuOpen; f != nil {
			go f()
		}
		return nil
	}
	if event != "clicked" {
		return nil
	}
	t.mu.Lock()
	it := t.items[id]
	t.mu.Unlock()
	if it != nil && it.OnClick != nil && !it.Disabled {
		go it.OnClick()
	}
	return nil
}

type menuEvent struct {
	ID        int32
	Event     string
	Data      dbus.Variant
	Timestamp uint32
}

func (o *menuObject) EventGroup(events []menuEvent) ([]int32, *dbus.Error) {
	for _, e := range events {
		_ = o.Event(e.ID, e.Event, e.Data, e.Timestamp)
	}
	return []int32{}, nil
}

func (o *menuObject) AboutToShow(id int32) (bool, *dbus.Error) {
	if id == 0 {
		if f := (*Tray)(o).OnMenuOpen; f != nil {
			go f()
		}
	}
	return false, nil
}

func (o *menuObject) AboutToShowGroup(ids []int32) ([]int32, []int32, *dbus.Error) {
	for _, id := range ids {
		_, _ = o.AboutToShow(id)
	}
	return []int32{}, []int32{}, nil
}

// iconPixmaps renders the monochrome mark as ARGB32 (network byte order) at
// the sizes panels ask for, with a red badge for the attention variant.
func iconPixmaps(attention bool) []pixmap {
	var out []pixmap
	for _, size := range []int{16, 22, 24, 32, 48, 64} {
		out = append(out, toPixmap(symbolicImage(size, attention)))
	}
	return out
}

func toPixmap(img *image.NRGBA) pixmap {
	size := img.Bounds().Dx()
	data := make([]byte, 0, size*size*4)
	for y := range size {
		for x := range size {
			c := img.NRGBAAt(x, y)
			data = append(data, c.A, c.R, c.G, c.B)
		}
	}
	return pixmap{W: int32(size), H: int32(size), Data: data}
}

// IconPNG is the Covey icon (192×192) the tray shows.
func IconPNG() []byte { return iconPNG }
