package page

// View is one browser context's options. The page suite runs two views; this is the only file that holds view numbers.
type View struct {
	Name   string
	Width  int
	Height int
	Scale  int
	Touch  bool // isMobile and hasTouch: taps are touch taps; false is a mouse
}

// phone is the Duo cover screen at device pixel ratio 3. 466x678 is unverified until the owner reads innerWidth on the device.
var phone = View{Name: "phone", Width: 466, Height: 678, Scale: 3, Touch: true}

var tablet = View{Name: "tablet", Width: 1280, Height: 800, Scale: 1}

var views = []View{phone, tablet}

// IsTablet reports whether this is the tablet view. A test of a mouse-only interaction returns early on the phone, with a comment.
func (v *View) IsTablet() bool { return !v.Touch }

// Between is a window just over the page's 640 px breakpoint, where the workspace is narrower than 640 px. It is not in the suite; one test opens it.
var Between = View{Name: "between", Width: 660, Height: 800, Scale: 1}
