package app

import (
	"os"
	"path/filepath"

	"github.com/egoist/mygo"
	"golang.org/x/sys/windows/registry"

	"github.com/Bush2021/fumi/locales"
)

// Windows lets only the user choose the default email app, in Settings.
// Fumi registers there as one: a ProgID that opens mailto links with it,
// named by Capabilities listed under RegisteredApplications. The
// uninstaller deletes them (installer.nsh).
const (
	mailProgID      = "Fumi.mailto"
	capabilitiesKey = `Software\Fumi\Capabilities`
)

const defaultMailSupported = true

func defaultMailNote() string { return locales.SettingsDefaultMailNoteWindows() }

var isDefaultMail = func() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\Shell\Associations\UrlAssociations\mailto\UserChoice`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	id, _, err := k.GetStringValue("ProgId")
	return err == nil && id == mailProgID
}

// makeDefaultMail registers Fumi and opens its page of Default apps in
// Settings, where the user picks it.
var makeDefaultMail = func() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	for _, v := range []struct{ path, name, value string }{
		{`Software\Classes\` + mailProgID, "", "Fumi"},
		{`Software\Classes\` + mailProgID + `\DefaultIcon`, "", `"` + exe + `",0`},
		{`Software\Classes\` + mailProgID + `\shell\open\command`, "", `"` + exe + `" "%1"`},
		{capabilitiesKey, "ApplicationName", "Fumi"},
		{capabilitiesKey, "ApplicationDescription", locales.SettingsDefaultMailDescription()},
		{capabilitiesKey + `\URLAssociations`, "mailto", mailProgID},
		{`Software\RegisteredApplications`, "Fumi", capabilitiesKey},
	} {
		k, _, err := registry.CreateKey(registry.CURRENT_USER, v.path, registry.SET_VALUE)
		if err != nil {
			return err
		}
		err = k.SetStringValue(v.name, v.value)
		k.Close()
		if err != nil {
			return err
		}
	}
	return mygo.Shell.OpenExternal("ms-settings:defaultapps?registeredAppUser=Fumi")
}
