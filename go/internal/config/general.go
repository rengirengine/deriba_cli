package config

import (
	"path/filepath"
	"slices"
	"strings"
)

// generalUsedVariables have an effect. The other lists contain variables of SmokePing that Deriba accepts and
// ignores, generalAcceptedVariables without a warning and generalIgnoredVariables with one.
var (
	generalUsedVariables     = []string{"datadir", "sendmail"}
	generalAcceptedVariables = []string{"owner", "contact", "display_name"}
	generalIgnoredVariables  = []string{
		"imgcache", "imgurl", "piddir", "cgiurl", "smokemail", "tmail", "syslogfacility", "syslogpriority",
		"concurrentprobes", "changeprocessnames", "changecgiprogramname", "pagedir", "precreateperms", "tmpdir", "linkstyle", "dyndir",
	}
	// generalMailVariables configure an SMTP server in SmokePing. Deriba sends alert mail only with the sendmail
	// program.
	generalMailVariables = []string{"mailhost", "mailuser", "mailpass"}
)

func (builder *configurationBuilder) buildGeneral() {
	general := &builder.configuration.General
	general.DataDirectory = builder.options.DefaultDataDirectory
	section, exists := builder.sections["General"]
	if !exists {
		return
	}
	builder.noRows(section, "General")
	builder.noSubsections(section, "General")
	for _, variable := range section.variables {
		builder.setGeneralVariable(general, variable)
	}
	if general.DataDirectory == "" {
		builder.fail(section.position, "the directory for the measurements is not set. Write its full path in *** General ***, "+
			"as in `datadir = /path/to/directory`")
	}
}

func (builder *configurationBuilder) setGeneralVariable(general *General, variable rawVariable) {
	switch {
	case variable.name == "datadir":
		builder.checkDataDirectory(variable.value, variable.position)
		general.DataDirectory = variable.value
	case variable.name == "sendmail":
		general.SendmailProgram = variable.value
	case variable.name == "offset":
		builder.warnAboutOffset(variable)
	case slices.Contains(generalAcceptedVariables, variable.name):
		// Deriba does not warn about these variables, because owner and contact are mandatory in SmokePing.
	case slices.Contains(generalMailVariables, variable.name):
		builder.warn(variable.position, "Deriba ignores %q and sends alert e-mails with the program sendmail. If your e-mail provider requires a login, "+
			"set sendmail to the full path of a program such as msmtp", variable.name)
	case slices.Contains(generalIgnoredVariables, variable.name):
		builder.warn(variable.position, "Deriba ignores %q, which only SmokePing uses", variable.name)
	default:
		knownNames := slices.Concat(generalUsedVariables, generalAcceptedVariables, generalMailVariables, generalIgnoredVariables)
		builder.unknownVariable(variable, "General", knownNames)
	}
}

// checkDataDirectory rejects a relative datadir. The daemon, its worker and the commands have different
// working directories, so they would use different data directories.
func (builder *configurationBuilder) checkDataDirectory(directory string, position Position) {
	if filepath.IsAbs(directory) {
		return
	}
	if strings.HasPrefix(directory, "~") {
		builder.fail(position, "datadir = %q is not valid, because Deriba does not replace ~ with the path of your home folder. Write the full path",
			directory)
		return
	}
	builder.fail(position, "datadir = %q is not valid, because the recorder and the Deriba commands run in different directories. "+
		"Write the full path, which begins with /", directory)
}
