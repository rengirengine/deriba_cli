package main

// This file contains `deriba license`, which prints the state of the license and adds a license.

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"deriba/internal/card"
	"deriba/internal/license"
)

const licenseUsage = `usage: deriba license [--json]
       deriba license add KEY

Print the state of your license, or add the KEY that you received by e-mail
after the payment. If the KEY is -, the command reads it from the standard
input. Deriba verifies the KEY on this computer without an internet connection.
Use sudo if Deriba runs for all users of this Mac.

All features are free for 14 days after the first start of the recorder or the
app. Afterwards, the full version is required for questions in your own words,
automatic explanations of problems by Claude or ChatGPT, automatic repairs, the
report for your internet provider, and measurements older than 24 hours in the
app. All other features remain free, and Deriba does not delete your
measurements.

A license is not required on Linux, on computers that are connected to a
company, or for a version of Deriba that you compiled yourself.

options:
  --json  print the state as JSON`

func licenseSubcommands() []command {
	return []command{{name: "add", usage: licenseUsage, run: runLicenseAdd}}
}

func runLicense(invocation *invocation, arguments []string) int {
	if len(arguments) == 0 || strings.HasPrefix(arguments[0], "-") {
		return runLicenseStatus(invocation, arguments)
	}
	return runSubcommand(invocation, "license", licenseUsage, licenseSubcommands(), arguments)
}

// lockedFunctions contains the functions that require a license after the trial. The commands block report,
// automatic and box. The app limits history to the latest 24 hours.
var lockedFunctions = []string{"history", "report", "automatic", "box"}

const price = "$19.99 once"

// waysToLicense returns the text that follows a sentence about the full version, without the final period.
func waysToLicense() string {
	return "The full version costs " + price + " at https://" + website + "/buy/. " +
		"After the payment, run `deriba license add KEY` with the license key that you receive by e-mail"
}

// keyOfBuild returns the public key with which this build verifies licenses. If the build does not contain a
// key and a website, nobody can buy a license for it. isSold is then false, and all functions are available.
func keyOfBuild() (publicKey ed25519.PublicKey, isSold bool) {
	publicKey, isValid := license.ReadPublicKey(licensePublicKey)
	return publicKey, isValid && website != ""
}

func licenseFiles(invocation *invocation) license.Files {
	return license.Files{
		License: filepath.Join(invocation.paths.RulesDirectory.Path, "license"),
		Trial:   filepath.Join(invocation.paths.StateDirectory.Path, "trial.json"),
	}
}

// readLicense returns the state of the license. isOfCompany comes from the stored rules, so it remains true
// while the server of the company is not responding.
func readLicense(invocation *invocation, isOfCompany bool) license.Status {
	publicKey, isSold := keyOfBuild()
	switch {
	case !isSold:
		return license.Status{State: license.StateUnlimited}
	case isOfCompany:
		return license.Status{State: license.StateCompany}
	}
	return licenseFiles(invocation).Status(publicKey, time.Now())
}

// readLicenseOfComputer is readLicense for commands that have not read the rules.
func readLicenseOfComputer(invocation *invocation) license.Status {
	return readLicense(invocation, limitOfCompany(context.Background(), invocation, newRepairEngine(invocation, "")).IsManaged)
}

// beginTrial starts the trial of 14 days when the recorder or the app first runs. While a company manages the
// computer, the trial does not start.
func beginTrial(invocation *invocation) {
	if readLicenseOfComputer(invocation).State == license.StateTrial {
		// If the file cannot be written, the trial does not end. The recorder must run nevertheless.
		_ = licenseFiles(invocation).BeginTrial(time.Now())
	}
}

// needsLicense returns true if the questions and the report are locked.
func (desk *repairDesk) needsLicense() bool {
	return desk.isUnlicensed || readLicense(desk.invocation, desk.rules.IsManaged()).State == license.StateExpired
}

// withoutLicense changes a card so that it says which function requires the full version. The App Store does
// not permit a reference to another shop, and its build does not contain one.
func withoutLicense(answer card.Card, function string) card.Card {
	answer.Headline = function + " requires the full version of Deriba."
	answer.TipKind = card.TipLicense
	// The reasons describe the connection and not the lock.
	answer.Why = []string{}
	if _, isSold := keyOfBuild(); isSold {
		answer.Tip = waysToLicense() + "."
	}
	return answer
}

// licenseDocument is the output of `deriba license --json`.
type licenseDocument struct {
	State license.State `json:"state"`
	// TrialEndsUnixSeconds is 0 if there is no trial or if it has not started.
	TrialEndsUnixSeconds int64 `json:"trial_ends_unix_seconds"`
	// Email is the address of the buyer.
	Email  string   `json:"email"`
	Locked []string `json:"locked"`
}

func runLicenseStatus(invocation *invocation, arguments []string) int {
	flagSet := newFlagSet("license")
	outputJSON := flagSet.Bool("json", false, "")
	problem := parseFlagsWithoutArguments(flagSet, arguments)
	if problem != nil {
		return printUsageProblem(invocation, licenseUsage, problem)
	}
	_, err := filesOfCompany(invocation)
	if err == nil {
		// The app runs this command when it starts. If Deriba is installed for all users, only the recorder starts
		// the trial.
		beginTrial(invocation)
	}
	status := readLicenseOfComputer(invocation)
	if !*outputJSON {
		fmt.Fprintln(invocation.stdout, describeLicense(status))
		return exitSuccess
	}
	document := licenseDocument{State: status.State, Email: status.Email, Locked: []string{}}
	if !status.TrialEnds.IsZero() {
		document.TrialEndsUnixSeconds = status.TrialEnds.Unix()
	}
	if status.State == license.StateExpired {
		document.Locked = lockedFunctions
	}
	return printJSON(invocation, document)
}

func describeLicense(status license.Status) string {
	ends := status.TrialEnds.Local().Format("January 2, 2006")
	switch {
	case status.State == license.StateUnlimited:
		return "This build of Deriba includes all features and does not require a license."
	case status.State == license.StateCompany:
		return "You can use all features without a license while this computer is connected to your company."
	case status.State == license.StateLicensed && status.Email == "":
		return "You can use all features, but Deriba cannot read the license that is stored on this computer. Add the license again with `deriba license add KEY`."
	case status.State == license.StateLicensed:
		return "You have the full version of Deriba, which was purchased with the e-mail address " + status.Email + "."
	case status.State == license.StateExpired:
		return "Your trial ended on " + ends + ". Run `deriba help license` to see which features now require the full version. " + waysToLicense() + "."
	case status.TrialEnds.IsZero():
		return "You can use all features free of charge for 14 days after the recorder or the app has started for the first time. " +
			"Run `deriba help license` to see which features require the full version afterwards. " + waysToLicense() + "."
	}
	return "You can use all features free of charge until " + ends + ". Run `deriba help license` to see which features require the full version afterwards. " + waysToLicense() + "."
}

func runLicenseAdd(invocation *invocation, arguments []string) int {
	words, problem := parseFlags(newFlagSet("license add"), arguments)
	if problem == nil && len(words) == 0 {
		problem = newUsageProblem("license add requires the KEY that you received by e-mail")
	}
	if problem != nil {
		return printUsageProblem(invocation, licenseUsage, problem)
	}
	publicKey, isSold := keyOfBuild()
	if !isSold {
		return printFailure(invocation, "Deriba did not store the license, because this build includes all features without a license")
	}
	// The license is stored in the directory of the recorder, like the membership in a company.
	_, err := filesOfCompany(invocation)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	key, err := argumentOrInput(invocation, strings.Join(words, ""))
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	added, err := licenseFiles(invocation).Add(key, publicKey)
	if err != nil {
		return printFailure(invocation, "Deriba did not store the license: %v", err)
	}
	fmt.Fprintf(invocation.stdout, "You now have the full version of Deriba, which was purchased with the e-mail address %s.\n", added.Email)
	return exitSuccess
}
