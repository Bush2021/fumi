package app

import "github.com/egoist/mygo"

// mailto is in urlSchemes of mygo.json, so macOS lists Fumi among the
// email apps; making it the default asks the user to confirm.
const defaultMailSupported = true

func defaultMailNote() string { return "" }

var isDefaultMail = func() bool { return mygo.App.IsURLSchemeRegistered("mailto") }

var makeDefaultMail = func() error { return mygo.App.RegisterURLScheme("mailto") }
