// Package repair changes the network settings of the computer to restore the connection. Each repair first
// saves the previous settings and then checks whether the problem is gone. If not, or if it is interrupted,
// the repair is undone (see Engine.Tend).
package repair

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"deriba/internal/system"
)

// ID is the name of a repair. Language models and servers can select only one of these names. Deriba never
// runs a command that it receives from them.
type ID string

const (
	OpenSignInPage   ID = "open_sign_in_page"
	TurnOnWiFi       ID = "turn_on_wifi"
	TurnOffProxy     ID = "turn_off_proxy"
	RenewAddress     ID = "renew_address"
	RestartWiFi      ID = "restart_wifi"
	DisconnectVPN    ID = "disconnect_vpn"
	ClearNameCache   ID = "clear_name_cache"
	ChangeNameServer ID = "change_name_server"
	TurnOffIPv6      ID = "turn_off_ipv6"
)

// Permission is the permission that a repair requires. A higher value includes the lower ones.
type Permission int

const (
	// PermissionOfNobody is used on Linux, where Deriba cannot make repairs.
	PermissionOfNobody Permission = -1
	// PermissionOfEveryone suffices for commands that all users may run.
	PermissionOfEveryone Permission = iota - 1
	// PermissionOfAdministrator is a user account in the group of the administrators.
	PermissionOfAdministrator
	// PermissionOfRoot is the permission of the helper.
	PermissionOfRoot
)

type Situation struct {
	Settings     system.Settings
	Reachability system.Reachability
	// Impossible contains the repairs that match the problem but cannot start, for example because a VPN or a
	// company manages the setting and Deriba could not restore it.
	Impossible []ID
}

type Repair struct {
	ID    ID
	Needs Permission
	// MayRunAlone is true if Deriba may run the repair automatically, provided that the rules allow it.
	// Otherwise, Deriba always asks.
	MayRunAlone bool
	// IsHarmless is true for a low-risk repair. The permission that the user gave at the first start
	// suffices to run it automatically.
	IsHarmless bool
	// HasUndo is true if the user can undo the repair later.
	HasUndo bool
	// IsTemporary is true if Deriba undoes the repair as soon as the previous settings work again.
	IsTemporary bool
	// CutsConnections is true if the repair interrupts all existing connections.
	CutsConnections bool
	// EndsAtOnce is true if the user has to continue, for example on a sign-in page. A check would be too early.
	EndsAtOnce bool

	// fits returns true if the repair can solve the current problem.
	fits func(situation Situation) bool
	// save returns the previous settings, or an error if the change could not be undone.
	save   func(ctx context.Context, runner system.Runner, situation Situation) (Saved, error)
	change func(ctx context.Context, hands hands, saved Saved) error
	// undo restores the previous settings. It must be safe if the change did not happen or if the user has
	// changed the settings since then.
	undo func(ctx context.Context, runner system.Runner, saved Saved) error
	// leftToDo is the instruction for the user if all attempts to undo the repair fail.
	leftToDo string
	// helped returns true if the problem is gone.
	helped func(situation Situation) bool
	// staysAnyway returns true if the change must be kept although the problem persists, because the user has to
	// continue. It is nil for most repairs.
	staysAnyway func(situation Situation) bool
	// isInEffect returns false if the user has changed the settings of a temporary repair. It is set for all
	// temporary repairs.
	isInEffect func(ctx context.Context, runner system.Runner, saved Saved) (bool, error)
	// oldWayWorks checks, without changing a setting, whether the previous settings of a temporary repair work
	// again. It is nil if this requires an undo.
	oldWayWorks func(ctx context.Context, checker system.Checker, saved Saved) bool
}

// hands contains the dependencies of a change: the command runner and the pause function.
type hands struct {
	runner system.Runner
	pause  func(ctx context.Context, duration time.Duration) error
}

func (hands hands) run(ctx context.Context, program string, arguments ...string) error {
	_, err := hands.runner.Run(ctx, program, arguments...)
	return err
}

// Saved contains the previous settings, which undo restores.
type Saved struct {
	Service string `json:"service"`
	Device  string `json:"device"`
	Router  string `json:"router"`
	// NameServers are the DNS servers that the computer used. TypedNameServers are the manually configured ones.
	NameServers      []string       `json:"name_servers,omitempty"`
	TypedNameServers []string       `json:"typed_name_servers,omitempty"`
	Proxies          []system.Proxy `json:"proxies,omitempty"`
	VPN              string         `json:"vpn,omitempty"`
}

func saveService(_ context.Context, _ system.Runner, situation Situation) (Saved, error) {
	settings := situation.Settings
	if settings.Service == "" {
		return Saved{}, errors.New("this computer does not have an active network service")
	}
	return Saved{Service: settings.Service, Device: settings.Device, Router: settings.Router}, nil
}

func works(situation Situation) bool { return situation.Reachability.Works() }

// Table contains the repairs in the order in which Deriba tries them. Causes come before their effects: for
// example, a sign-in page also blocks DNS servers.
var Table = []Repair{
	{
		ID:         OpenSignInPage,
		EndsAtOnce: true,
		fits:       func(situation Situation) bool { return situation.Reachability.NeedsSignIn },
		save:       saveService,
		change: func(ctx context.Context, hands hands, _ Saved) error {
			return hands.run(ctx, "open", system.SignInAddress)
		},
	},
	{
		ID:      TurnOnWiFi,
		Needs:   PermissionOfAdministrator,
		HasUndo: true,
		fits: func(situation Situation) bool {
			settings := situation.Settings
			return settings.WiFiDevice != "" && !settings.WiFiIsOn && settings.Router == "" && !situation.Reachability.Internet
		},
		save: saveWiFi,
		change: func(ctx context.Context, hands hands, saved Saved) error {
			return hands.run(ctx, "networksetup", "-setairportpower", saved.Device, "on")
		},
		undo: func(ctx context.Context, runner system.Runner, saved Saved) error {
			_, err := runner.Run(ctx, "networksetup", "-setairportpower", saved.Device, "off")
			return err
		},
		leftToDo: "Deriba could not turn off Wi-Fi again. Open System Settings, select Wi-Fi and turn it off.",
		helped:   func(situation Situation) bool { return works(situation) || situation.Reachability.NeedsSignIn },
		// In a new location, the user first has to choose a network and enter its password.
		staysAnyway: func(situation Situation) bool { return situation.Settings.WiFiIsOn },
	},
	{
		ID:          TurnOffProxy,
		Needs:       PermissionOfAdministrator,
		MayRunAlone: true,
		HasUndo:     true,
		IsTemporary: true,
		fits: func(situation Situation) bool {
			return !situation.Reachability.Proxies && !situation.Reachability.NothingAnswers()
		},
		save: saveProxies,
		change: func(ctx context.Context, hands hands, saved Saved) error {
			return setProxies(ctx, hands.runner, saved, "off")
		},
		undo: func(ctx context.Context, runner system.Runner, saved Saved) error {
			return setProxies(ctx, runner, saved, "on")
		},
		leftToDo: "Deriba could not turn on the proxy again. Open System Settings, select Network and then your connection, " +
			"click Details, select Proxies, and turn on the proxy.",
		helped: works,
		isInEffect: func(ctx context.Context, runner system.Runner, saved Saved) (bool, error) {
			for _, proxy := range saved.Proxies {
				isOn, err := isProxyOn(ctx, runner, saved.Service, proxy.Kind)
				if err != nil || isOn {
					return false, err
				}
			}
			return true, nil
		},
		oldWayWorks: func(ctx context.Context, checker system.Checker, saved Saved) bool {
			return checker.ProxiesAnswer(ctx, saved.Proxies)
		},
	},
	{
		ID:              RenewAddress,
		Needs:           PermissionOfRoot,
		MayRunAlone:     true,
		IsHarmless:      true,
		CutsConnections: true,
		// Restarting Wi-Fi also renews the address. This repair is only for wired connections and for computers
		// with a self-assigned address.
		fits: func(situation Situation) bool {
			settings := situation.Settings
			isOnCable := settings.Address != "" && !settings.IsWiFi()
			return situation.Reachability.NothingAnswers() && settings.UsesDHCP && (isOnCable || settings.HasOwnAddress)
		},
		save: saveService,
		change: func(ctx context.Context, hands hands, saved Saved) error {
			return hands.run(ctx, "scutil", "--renew", saved.Device)
		},
		helped: works,
	},
	{
		ID:              RestartWiFi,
		Needs:           PermissionOfAdministrator,
		MayRunAlone:     true,
		IsHarmless:      true,
		CutsConnections: true,
		fits: func(situation Situation) bool {
			settings := situation.Settings
			return situation.Reachability.NothingAnswers() && settings.IsWiFi() && settings.WiFiIsOn
		},
		save:   saveWiFi,
		change: restartWiFi,
		// Wi-Fi was on before the repair, so the undo of an interrupted repair turns it on.
		undo: func(ctx context.Context, runner system.Runner, saved Saved) error {
			_, err := runner.Run(ctx, "networksetup", "-setairportpower", saved.Device, "on")
			return err
		},
		leftToDo: "Deriba could not turn on Wi-Fi again. Open System Settings, select Wi-Fi and turn it on.",
		helped:   works,
	},
	{
		ID:      DisconnectVPN,
		HasUndo: true,
		fits: func(situation Situation) bool {
			reachability := situation.Reachability
			return !reachability.Internet && reachability.InternetPastVPN && len(situation.Settings.ConnectedVPNs()) == 1
		},
		save: saveVPN,
		change: func(ctx context.Context, hands hands, saved Saved) error {
			return hands.run(ctx, "scutil", "--nc", "stop", saved.VPN)
		},
		undo: func(ctx context.Context, runner system.Runner, saved Saved) error {
			_, err := runner.Run(ctx, "scutil", "--nc", "start", saved.VPN)
			return err
		},
		leftToDo: "Deriba could not connect the VPN again. Connect the VPN in its app or in System Settings, under VPN.",
		// Some VPNs reconnect automatically. The repair has then not helped.
		helped: func(situation Situation) bool {
			return works(situation) && len(situation.Settings.ConnectedVPNs()) == 0
		},
	},
	{
		ID:          ClearNameCache,
		Needs:       PermissionOfRoot,
		MayRunAlone: true,
		IsHarmless:  true,
		fits: func(situation Situation) bool {
			reachability := situation.Reachability
			return reachability.Internet && !reachability.Names && reachability.NameServers
		},
		save: saveService,
		change: func(ctx context.Context, hands hands, _ Saved) error {
			err := hands.run(ctx, "dscacheutil", "-flushcache")
			return errors.Join(err, hands.run(ctx, "killall", "-HUP", "mDNSResponder"))
		},
		helped: works,
	},
	{
		ID:          ChangeNameServer,
		Needs:       PermissionOfAdministrator,
		MayRunAlone: true,
		HasUndo:     true,
		IsTemporary: true,
		fits: func(situation Situation) bool {
			reachability := situation.Reachability
			isOfVPN := situation.Settings.NameServersOfVPN || len(situation.Settings.ConnectedVPNs()) > 0
			return reachability.Internet && !reachability.NameServers && reachability.OtherNameServers && !isOfVPN
		},
		save: saveNameServers,
		change: func(ctx context.Context, hands hands, saved Saved) error {
			return setNameServers(ctx, hands.runner, saved.Service, system.PublicNameServers)
		},
		undo: restoreNameServers,
		leftToDo: "Deriba could not restore your DNS servers. Open System Settings, select Network and then your connection, " +
			"click Details, select DNS, and remove 1.1.1.1 and 9.9.9.9. If you had entered other DNS servers before the repair, enter them again.",
		helped: works,
		isInEffect: func(ctx context.Context, runner system.Runner, saved Saved) (bool, error) {
			present, err := system.ReadTypedNameServers(ctx, runner, saved.Service)
			return system.AreFromDeriba(present), err
		},
		oldWayWorks: func(ctx context.Context, checker system.Checker, saved Saved) bool {
			return checker.AnswersNames(ctx, saved.NameServers)
		},
	},
	{
		ID:          TurnOffIPv6,
		Needs:       PermissionOfAdministrator,
		MayRunAlone: true,
		HasUndo:     true,
		IsTemporary: true,
		fits: func(situation Situation) bool {
			return situation.Reachability.BrokenIPv6 && situation.Settings.IPv6 == ipv6Automatic
		},
		save: saveService,
		change: func(ctx context.Context, hands hands, saved Saved) error {
			return hands.run(ctx, "networksetup", "-setv6off", saved.Service)
		},
		undo: restoreIPv6,
		leftToDo: "Deriba could not turn on IPv6 again. Open System Settings, select Network and then your connection, " +
			"click Details, select TCP/IP, and set Configure IPv6 to Automatically.",
		helped: func(situation Situation) bool { return works(situation) && !situation.Reachability.BrokenIPv6 },
		isInEffect: func(ctx context.Context, runner system.Runner, saved Saved) (bool, error) {
			present, err := system.ReadIPv6(ctx, runner, saved.Service)
			return present == ipv6Off, err
		},
	},
}

const (
	// ipv6Automatic is the only setting that the repair can restore. The setting "Manual" also contains an
	// address that Deriba does not save.
	ipv6Automatic = "Automatic"
	ipv6Off       = "Off"
)

func Find(id ID) (Repair, bool) {
	index := slices.IndexFunc(Table, func(repair Repair) bool { return repair.ID == id })
	if index < 0 {
		return Repair{}, false
	}
	return Table[index], true
}

// Fitting returns the repairs that match the current problem and require at most this permission.
func Fitting(situation Situation, permission Permission) []Repair {
	return slices.DeleteFunc(slices.Clone(Table), func(repair Repair) bool {
		return repair.Needs > permission || !repair.fits(situation)
	})
}

func saveWiFi(_ context.Context, _ system.Runner, situation Situation) (Saved, error) {
	settings := situation.Settings
	if settings.WiFiDevice == "" {
		return Saved{}, errors.New("this Mac does not have a Wi-Fi interface")
	}
	return Saved{Service: settings.Service, Device: settings.WiFiDevice, Router: settings.Router}, nil
}

// timeWithoutWiFi is long enough for macOS to end the connection.
const timeWithoutWiFi = 2 * time.Second

func restartWiFi(ctx context.Context, hands hands, saved Saved) error {
	err := hands.run(ctx, "networksetup", "-setairportpower", saved.Device, "off")
	if err != nil {
		return err
	}
	err = hands.pause(ctx, timeWithoutWiFi)
	if err != nil {
		return err
	}
	return hands.run(ctx, "networksetup", "-setairportpower", saved.Device, "on")
}

func saveVPN(_ context.Context, _ system.Runner, situation Situation) (Saved, error) {
	vpns := situation.Settings.ConnectedVPNs()
	if len(vpns) != 1 {
		return Saved{}, errors.New("Deriba can disconnect the VPN only while exactly one VPN is connected")
	}
	settings := situation.Settings
	return Saved{Service: settings.Service, Device: settings.Device, Router: settings.Router, VPN: vpns[0].ID}, nil
}

// ErrOfCompany is returned if a VPN or a company manages the setting. The setting does not belong to the
// network service, so Deriba could not restore it.
var ErrOfCompany = errors.New("a VPN or your company manages this setting")

func saveNameServers(_ context.Context, _ system.Runner, situation Situation) (Saved, error) {
	settings := situation.Settings
	if len(settings.TypedNameServers) > 0 && !slices.Equal(settings.TypedNameServers, settings.NameServers) {
		return Saved{}, ErrOfCompany
	}
	return Saved{
		Service: settings.Service, Device: settings.Device, Router: settings.Router,
		NameServers: settings.NameServers, TypedNameServers: settings.TypedNameServers,
	}, nil
}

// setNameServers sets the DNS servers of a network service. The argument "empty" makes macOS use the servers
// of the router.
func setNameServers(ctx context.Context, runner system.Runner, service string, servers []string) error {
	if len(servers) == 0 {
		servers = []string{"empty"}
	}
	_, err := runner.Run(ctx, "networksetup", append([]string{"-setdnsservers", service}, servers...)...)
	return err
}

// restoreNameServers does nothing if the user has configured other DNS servers since the repair.
func restoreNameServers(ctx context.Context, runner system.Runner, saved Saved) error {
	present, err := system.ReadTypedNameServers(ctx, runner, saved.Service)
	if err != nil {
		return err
	}
	if !system.AreFromDeriba(present) {
		return nil
	}
	return setNameServers(ctx, runner, saved.Service, saved.TypedNameServers)
}

// restoreIPv6 does nothing if the user has already turned IPv6 on, automatically or with a manual address.
func restoreIPv6(ctx context.Context, runner system.Runner, saved Saved) error {
	present, err := system.ReadIPv6(ctx, runner, saved.Service)
	if err != nil || present != ipv6Off {
		return err
	}
	_, err = runner.Run(ctx, "networksetup", "-setv6automatic", saved.Service)
	return err
}

// saveProxies returns ErrOfCompany if an active proxy is not turned on in the settings of the network
// service.
func saveProxies(ctx context.Context, runner system.Runner, situation Situation) (Saved, error) {
	settings := situation.Settings
	saved := Saved{Service: settings.Service, Device: settings.Device, Router: settings.Router}
	for _, proxy := range settings.Proxies {
		isOn, err := isProxyOn(ctx, runner, settings.Service, proxy.Kind)
		if err != nil {
			return Saved{}, err
		}
		if !isOn {
			return Saved{}, ErrOfCompany
		}
		saved.Proxies = append(saved.Proxies, proxy)
	}
	return saved, nil
}

// isProxyOn reads the settings of the network service, which do not contain the proxies of a VPN or a
// configuration profile.
func isProxyOn(ctx context.Context, runner system.Runner, service string, kind system.ProxyKind) (bool, error) {
	question := "-get" + string(kind)
	if kind == system.ProxyAutomatic {
		question += "url"
	}
	text, err := runner.Run(ctx, "networksetup", question, service)
	return strings.Contains(text, "Enabled: Yes"), err
}

func setProxies(ctx context.Context, runner system.Runner, saved Saved, state string) error {
	var problems []error
	for _, proxy := range saved.Proxies {
		_, err := runner.Run(ctx, "networksetup", "-set"+string(proxy.Kind)+"state", saved.Service, state)
		problems = append(problems, err)
	}
	return errors.Join(problems...)
}
