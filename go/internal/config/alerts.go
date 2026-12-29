package config

import "deriba/internal/alertpattern"

// alertsVariables may appear directly in *** Alerts ***, alertDefinitionVariables in the section of an alert.
var (
	alertsVariables          = []string{"to", "from", "edgetrigger", "mailtemplate"}
	alertDefinitionVariables = []string{"type", "pattern", "comment", "to", "edgetrigger", "priority", "mailtemplate"}
)

// alertDefaults are the values in *** Alerts *** that apply to alerts without their own.
type alertDefaults struct {
	recipients    string
	recipientList []Recipient
	edgeTrigger   bool
}

func (builder *configurationBuilder) buildAlerts() {
	alerts := &builder.configuration.Alerts
	alerts.Definitions = map[string]*AlertDefinition{}
	section, exists := builder.sections["Alerts"]
	if !exists {
		return
	}
	builder.noRows(section, "Alerts")
	defaults := builder.readAlertsVariables(section)
	for _, alertSection := range section.children {
		definition, ok := builder.buildAlertDefinition(alertSection, defaults)
		if !ok {
			builder.invalidAlerts[alertSection.name] = true
			continue
		}
		alerts.Definitions[alertSection.name] = definition
		alerts.Order = append(alerts.Order, alertSection.name)
	}
}

func (builder *configurationBuilder) readAlertsVariables(section *rawNode) alertDefaults {
	alerts := &builder.configuration.Alerts
	var defaults alertDefaults
	for _, variable := range section.variables {
		switch variable.name {
		case "to":
			defaults.recipients = variable.value
			defaults.recipientList = builder.parseToVariable(variable)
		case "from":
			alerts.Sender = variable.value
		case "edgetrigger":
			defaults.edgeTrigger = builder.readYesOrNo(variable)
		case "mailtemplate":
			builder.warnAboutMailTemplate(variable)
		default:
			builder.unknownVariable(variable, "Alerts", alertsVariables)
		}
	}
	return defaults
}

// buildAlertDefinition returns false and records an error if the section is not a valid alert.
func (builder *configurationBuilder) buildAlertDefinition(section *rawNode, defaults alertDefaults) (*AlertDefinition, bool) {
	sectionName := "Alerts." + section.name
	builder.noRows(section, sectionName)
	builder.noSubsections(section, sectionName)
	definition := &AlertDefinition{
		Name:          section.name,
		Recipients:    defaults.recipients,
		RecipientList: defaults.recipientList,
		EdgeTrigger:   defaults.edgeTrigger,
	}
	var typeVariable *rawVariable
	var patternVariable *rawVariable
	for index := range section.variables {
		variable := &section.variables[index]
		switch variable.name {
		case "type":
			typeVariable = variable
		case "pattern":
			patternVariable = variable
		default:
			builder.setAlertVariable(definition, *variable, sectionName)
		}
	}
	if typeVariable == nil || patternVariable == nil {
		builder.fail(section.position, "the alert %s is incomplete. Write `type = loss` with a pattern in percent, such as `pattern = >10%%`, "+
			"or `type = rtt` with a pattern in milliseconds, such as `pattern = >100`", section.name)
		return nil, false
	}
	pattern, ok := builder.parseAlertPattern(*typeVariable, *patternVariable)
	if !ok {
		return nil, false
	}
	definition.Type = pattern.Kind
	definition.Pattern = pattern
	if definition.Recipients == "" {
		builder.warn(section.position, "the alert %s does not have a recipient. Deriba records the alert, but notifies only the recipients in the "+
			"alertee settings of the targets. Write `to = notification` to receive desktop notifications", section.name)
	}
	return definition, true
}

func (builder *configurationBuilder) setAlertVariable(definition *AlertDefinition, variable rawVariable, sectionName string) {
	switch variable.name {
	case "comment":
		definition.Comment = variable.value
	case "to":
		definition.Recipients = variable.value
		definition.RecipientList = builder.parseToVariable(variable)
	case "edgetrigger":
		definition.EdgeTrigger = builder.readYesOrNo(variable)
	case "priority":
		builder.warn(variable.position, "priority does not have an effect in Deriba, which sends notifications for all alerts whose patterns match")
	case "mailtemplate":
		builder.warnAboutMailTemplate(variable)
	default:
		builder.unknownVariable(variable, sectionName, alertDefinitionVariables)
	}
}

func (builder *configurationBuilder) warnAboutMailTemplate(variable rawVariable) {
	builder.warn(variable.position, "Deriba ignores mailtemplate and sends all alert e-mails with its own text")
}

func (builder *configurationBuilder) parseAlertPattern(typeVariable rawVariable, patternVariable rawVariable) (*alertpattern.Pattern, bool) {
	kind, err := alertpattern.ParseKind(typeVariable.value)
	if err != nil {
		builder.fail(typeVariable.position, "%v", err)
		return nil, false
	}
	pattern, err := alertpattern.Parse(kind, patternVariable.value)
	if err != nil {
		builder.fail(patternVariable.position, "%v", err)
		return nil, false
	}
	return pattern, true
}

func (builder *configurationBuilder) parseToVariable(variable rawVariable) []Recipient {
	recipients, err := parseRecipients(variable.value)
	if err != nil {
		builder.fail(variable.position, "to = %q: %v", variable.value, err)
	}
	builder.checkRecipientPrograms(recipients, variable.position)
	return recipients
}
