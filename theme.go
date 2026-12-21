package main

import (
	_ "embed"
	"image"
	"image/color"
	"log"
	"slices"
	"strings"

	"gioui.org/font"
	"gioui.org/font/gofont"
	"gioui.org/font/opentype"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"
	"gioui.org/widget/material"
)

type (
	C = layout.Context
	D = layout.Dimensions
)

// The bundled code font is the build of JetBrains Mono without ligatures.
//
//go:embed fonts/JetBrainsMonoNL-Regular.ttf
var monoTTF []byte

func rgb(c uint32) color.NRGBA {
	return color.NRGBA{R: uint8(c >> 16), G: uint8(c >> 8), B: uint8(c), A: 0xff}
}

var (
	colBg           = rgb(0x1e1f22)
	colFg           = rgb(0xd4d4d4)
	colDim          = rgb(0x8b8b8b)
	colAccent       = rgb(0x6cb6ff)
	colPanelHead    = rgb(0x2a2b2f)
	colHandle       = rgb(0x35373b)
	colSelected     = rgb(0x2d4f7c)
	colPinned       = rgb(0x5a3d1c) // the selection that another is compared with
	colCursor       = rgb(0x37373d)
	colHover        = rgb(0x45474d)
	colButtonBorder = rgb(0x7a8296)
	colModified     = rgb(0xe2c08d)
	colAdded        = rgb(0x73c991)
	colDeleted      = rgb(0xf14c4c)

	colRowRemoved  = rgb(0x4b1818)
	colRowAdded    = rgb(0x1e3a1e)
	colRowEditOld  = rgb(0x3a2a1a)
	colRowEditNew  = rgb(0x2a3a1a)
	colMarkRemoved = rgb(0x8a3030)
	colMarkAdded   = rgb(0x2f7a2f)
	// Moved lines have one color where they left and another where they
	// arrived, indexed by side.
	colRowMoved     = [2]color.NRGBA{rgb(0x3a2142), rgb(0x1b3446)}
	colMoveChip     = rgb(0x4a4a8a)
	colTextSelected = color.NRGBA{R: 0x4f, G: 0x8f, B: 0xe0, A: 0x70}
	colMapMoved     = [2]color.NRGBA{rgb(0xc678dd), rgb(0x56b6c2)}
	colRowAbsent    = rgb(0x191a1c)
	colRowFold      = rgb(0x25262a)
	colGutter       = rgb(0x6b6b6b)

	laneColors = []color.NRGBA{
		rgb(0x6cb6ff), rgb(0xc586c0), rgb(0xe5a04b), rgb(0x73c991),
		rgb(0xf47067), rgb(0x56c8d8), rgb(0xd7ba7d),
	}
)

func newTheme() (*material.Theme, font.Font) {
	face, err := opentype.Parse(monoTTF)
	if err != nil {
		log.Fatalf("parse embedded font: %v", err)
	}
	mono := font.Font{Typeface: "JetBrains Mono NL"}
	fonts := append(gofont.Collection(), font.FontFace{Font: mono, Face: face})
	th := material.NewTheme()
	th.Shaper = text.NewShaper(text.WithCollection(fonts))
	// The shaper looks for a missing character only in the families a font
	// names, so both fonts name the emoji font of the system as their last
	// resort. Comments from review bots are full of emoji.
	th.Face = "Go, " + mono.Typeface + ", emoji"
	mono.Typeface += ", emoji"
	th.TextSize = 13
	th.Palette = material.Palette{Bg: colBg, Fg: colFg, ContrastBg: colSelected, ContrastFg: rgb(0xffffff)}
	return th, mono
}

// cellMetrics is the size of one character cell of the code font.
type cellMetrics struct {
	metric  unit.Metric
	advance float32
	height  int
}

// measure updates the code font metrics when the display scale changes.
func (a *App) measure(gtx C) {
	if a.cell.metric == gtx.Metric && a.cell.advance != 0 {
		return
	}
	const n = 100
	m := op.Record(gtx.Ops)
	d := a.code(strings.Repeat("0", n), colFg).Layout(unbounded(gtx))
	m.Stop()
	a.cell = cellMetrics{gtx.Metric, float32(d.Size.X) / n, d.Size.Y}
}

// unbounded returns gtx with no minimum size and no practical maximum.
func unbounded(gtx C) C {
	gtx.Constraints = layout.Constraints{Max: image.Pt(1<<24, 1<<24)}
	return gtx
}

// label returns one line of text in the interface font.
func (a *App) label(s string, c color.NRGBA) material.LabelStyle {
	l := material.Body1(a.th, s)
	l.Color = c
	l.MaxLines = 1
	return l
}

// bold returns a label in bold type if on is set.
func bold(l material.LabelStyle, on bool) material.LabelStyle {
	if on {
		l.Font.Weight = font.Bold
	}
	return l
}

// code returns one line of text in the code font.
func (a *App) code(s string, c color.NRGBA) material.LabelStyle {
	l := a.label(s, c)
	l.Font = a.mono
	return l
}

// fill returns a widget that paints its minimum size, for layout.Background.
func fill(c color.NRGBA) layout.Widget {
	return func(gtx C) D {
		fillRect(gtx, image.Rectangle{Max: gtx.Constraints.Min}, c)
		return D{Size: gtx.Constraints.Min}
	}
}

func fillRect(gtx C, r image.Rectangle, c color.NRGBA) {
	paint.FillShape(gtx.Ops, c, clip.Rect(r).Op())
}

func fixedWidth(gtx C, width unit.Dp, w layout.Widget) D {
	gtx.Constraints.Min.X = gtx.Dp(width)
	gtx.Constraints.Max.X = gtx.Dp(width)
	return w(gtx)
}

// panel lays out a header row above a body that takes the remaining space.
// The header of the focused panel is underlined.
func panel(gtx C, focused bool, header, body layout.Widget) D {
	return layout.Flex{Axis: layout.Vertical}.Layout(gtx,
		layout.Rigid(func(gtx C) D {
			gtx.Constraints.Min.X = gtx.Constraints.Max.X
			return layout.Background{}.Layout(gtx,
				func(gtx C) D {
					size := gtx.Constraints.Min
					fillRect(gtx, image.Rectangle{Max: size}, colPanelHead)
					if focused {
						fillRect(gtx, image.Rect(0, size.Y-gtx.Dp(2), size.X, size.Y), colAccent)
					}
					return D{Size: size}
				},
				func(gtx C) D {
					return layout.Inset{Left: 8, Right: 8, Top: 4, Bottom: 4}.Layout(gtx, header)
				})
		}),
		layout.Flexed(1, body),
	)
}

// toggle draws the switch whose state is second, with a segment for each
// label. A click on the inactive segment calls set before the switch is
// drawn, so that it shows the new state in the same frame.
func (a *App) toggle(gtx C, clicks *[2]widget.Clickable, second *bool, set func(second bool)) D {
	switches := a.switches()
	labels := switches[slices.IndexFunc(switches, func(s viewSwitch) bool { return s.second == second })].labels
	active := 0
	if *second {
		active = 1
	}
	for i := range clicks {
		if clicks[i].Clicked(gtx) && i != active {
			set(i == 1)
			active = i
			gtx.Execute(op.InvalidateCmd{})
		}
	}
	segment := func(i int) layout.FlexChild {
		return layout.Rigid(func(gtx C) D {
			return clicks[i].Layout(gtx, func(gtx C) D {
				pointer.CursorPointer.Add(gtx.Ops)
				bg, fg := colBg, colDim
				switch {
				case i == active:
					bg, fg = colSelected, rgb(0xffffff)
				case clicks[i].Hovered():
					bg, fg = colHover, colFg
				}
				return layout.Background{}.Layout(gtx, fill(bg), func(gtx C) D {
					return layout.Inset{Left: 8, Right: 8, Top: 1, Bottom: 1}.Layout(gtx, a.label(labels[i], fg).Layout)
				})
			})
		})
	}
	// A frame around both segments shows that they are one switch.
	return layout.Background{}.Layout(gtx, fill(colHandle), func(gtx C) D {
		return layout.UniformInset(1).Layout(gtx, func(gtx C) D {
			return layout.Flex{}.Layout(gtx, segment(0), segment(1))
		})
	})
}

// button draws a button that performs an action. It is rounded and
// outlined, to tell it from the segments of a toggle, which only change
// what is shown. A primary button is filled.
func (a *App) button(gtx C, click *widget.Clickable, label string, primary bool) D {
	return click.Layout(gtx, func(gtx C) D {
		pointer.CursorPointer.Add(gtx.Ops)
		return layout.Background{}.Layout(gtx,
			func(gtx C) D {
				box := clip.UniformRRect(image.Rectangle{Max: gtx.Constraints.Min}, gtx.Dp(9))
				switch {
				case primary && click.Hovered():
					paint.FillShape(gtx.Ops, rgb(0x3f8f5f), box.Op(gtx.Ops))
				case primary:
					paint.FillShape(gtx.Ops, rgb(0x2f6f4a), box.Op(gtx.Ops))
				case click.Hovered():
					paint.FillShape(gtx.Ops, colHover, box.Op(gtx.Ops))
				}
				paint.FillShape(gtx.Ops, colButtonBorder, clip.Stroke{Path: box.Path(gtx.Ops), Width: float32(gtx.Dp(1))}.Op())
				return D{Size: gtx.Constraints.Min}
			},
			func(gtx C) D {
				return layout.Inset{Left: 10, Right: 10, Top: 1, Bottom: 1}.Layout(gtx, a.label(label, colFg).Layout)
			})
	})
}

// scrollIntoView adjusts a list so that item i is visible.
func scrollIntoView(l *widget.List, i int) {
	p := &l.Position
	switch {
	case i <= p.First:
		p.First, p.Offset = i, 0
	case p.Count > 2 && i >= p.First+p.Count-2:
		p.First, p.Offset = i-p.Count+3, 0
	default:
		return
	}
	p.BeforeEnd = true
}
