package app

import (
	"slices"
	"strings"
	"testing"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/modules/ambient"
	"github.com/anggasct/aura/internal/modules/child"
	"github.com/anggasct/aura/internal/modules/commandcenter"
	"github.com/anggasct/aura/internal/modules/goals"
	"github.com/anggasct/aura/internal/modules/memory"
	"github.com/anggasct/aura/internal/modules/memory/memorytest"
	"github.com/anggasct/aura/internal/modules/profile"
	"github.com/anggasct/aura/internal/modules/profile/profiletest"
	"github.com/anggasct/aura/internal/modules/purchases"
	"github.com/anggasct/aura/internal/modules/skills"
	"github.com/anggasct/aura/internal/modules/smarthome"
	"github.com/anggasct/aura/internal/modules/staff"
	"github.com/anggasct/aura/internal/platform/operation"
	"github.com/anggasct/aura/internal/platform/operation/operationtest"
	"github.com/anggasct/aura/internal/platform/turn"
)

func groupNames(catalogs []operation.Catalog) []string {
	names := make([]string, 0, len(catalogs))
	for i := range catalogs {
		names = append(names, catalogs[i].Group.Name)
	}
	return names
}

func TestAServerOffersAModuleGroupOnlyWhenTheModuleIsEnabled(t *testing.T) {
	t.Parallel()
	enabledProfile := profile.Default()
	disabledChildren := child.Default()
	disabledChildren.Enabled = false
	enabledCommandCenter := commandcenter.Default()
	enabledCommandCenter.Enabled = true
	disabledCommandCenter := commandcenter.Default()
	disabledCommandCenter.Enabled = false
	enabledSkills := skills.Default()
	disabledSkills := skills.Default()
	disabledSkills.Enabled = false
	enabledStaff := staff.Default()
	enabledStaff.Enabled = true
	disabledStaff := staff.Default()
	disabledStaff.Enabled = false
	cases := []struct {
		name          string
		memory        bool
		goals         bool
		smarthome     bool
		ambient       bool
		meetings      bool
		purchases     bool
		profile       *profile.Config
		children      *child.Config
		commandCenter *commandcenter.Config
		staff         *staff.Config
		skills        *skills.Config
		absent        []string
	}{
		{name: "neither module", goals: true, smarthome: true, ambient: true, meetings: true, purchases: true, children: child.Default(), commandCenter: enabledCommandCenter, staff: enabledStaff, skills: &enabledSkills, absent: []string{memory.GroupName, profile.GroupName}},
		{name: "memory only", memory: true, goals: true, smarthome: true, ambient: true, meetings: true, purchases: true, children: child.Default(), commandCenter: enabledCommandCenter, staff: enabledStaff, skills: &enabledSkills, absent: []string{profile.GroupName}},
		{name: "profile only", goals: true, smarthome: true, ambient: true, meetings: true, purchases: true, profile: &enabledProfile, children: child.Default(), commandCenter: enabledCommandCenter, staff: enabledStaff, skills: &enabledSkills, absent: []string{memory.GroupName}},
		{name: "a profile section that is switched off", goals: true, smarthome: true, ambient: true, meetings: true, purchases: true, profile: &profile.Config{}, children: child.Default(), commandCenter: enabledCommandCenter, staff: enabledStaff, skills: &enabledSkills, absent: []string{memory.GroupName, profile.GroupName}},
		{name: "goals switched off", memory: true, goals: false, smarthome: true, ambient: true, meetings: true, purchases: true, profile: &enabledProfile, children: child.Default(), commandCenter: enabledCommandCenter, staff: enabledStaff, skills: &enabledSkills, absent: []string{goals.GroupName}},
		{name: "smarthome switched off", memory: true, goals: true, smarthome: false, ambient: true, meetings: true, purchases: true, profile: &enabledProfile, children: child.Default(), commandCenter: enabledCommandCenter, staff: enabledStaff, skills: &enabledSkills},
		{name: "ambient switched off", memory: true, goals: true, smarthome: true, ambient: false, meetings: true, purchases: true, profile: &enabledProfile, children: child.Default(), commandCenter: enabledCommandCenter, staff: enabledStaff, skills: &enabledSkills, absent: []string{ambient.GroupName}},
		{name: "meetings switched off", memory: true, goals: true, smarthome: true, ambient: true, meetings: false, purchases: true, profile: &enabledProfile, children: child.Default(), commandCenter: enabledCommandCenter, staff: enabledStaff, skills: &enabledSkills},
		{name: "purchases switched off", memory: true, goals: true, smarthome: true, ambient: true, meetings: true, purchases: false, profile: &enabledProfile, children: child.Default(), commandCenter: enabledCommandCenter, staff: enabledStaff, skills: &enabledSkills, absent: []string{purchases.GroupName}},
		{name: "children switched off", memory: true, goals: true, smarthome: true, ambient: true, meetings: true, purchases: true, profile: &enabledProfile, children: disabledChildren, commandCenter: enabledCommandCenter, staff: enabledStaff, skills: &enabledSkills, absent: []string{child.GroupName, staff.GroupName}},
		{name: "children absent", memory: true, goals: true, smarthome: true, ambient: true, meetings: true, purchases: true, profile: &enabledProfile, children: nil, commandCenter: enabledCommandCenter, staff: enabledStaff, skills: &enabledSkills, absent: []string{child.GroupName, staff.GroupName}},
		{name: "command center switched off", memory: true, goals: true, smarthome: true, ambient: true, meetings: true, purchases: true, profile: &enabledProfile, children: child.Default(), commandCenter: disabledCommandCenter, staff: enabledStaff, skills: &enabledSkills, absent: []string{commandcenter.GroupName}},
		{name: "command center absent", memory: true, goals: true, smarthome: true, ambient: true, meetings: true, purchases: true, profile: &enabledProfile, children: child.Default(), commandCenter: nil, staff: enabledStaff, skills: &enabledSkills, absent: []string{commandcenter.GroupName}},
		{name: "staff switched off", memory: true, goals: true, smarthome: true, ambient: true, meetings: true, purchases: true, profile: &enabledProfile, children: child.Default(), commandCenter: enabledCommandCenter, staff: disabledStaff, skills: &enabledSkills, absent: []string{staff.GroupName}},
		{name: "staff absent", memory: true, goals: true, smarthome: true, ambient: true, meetings: true, purchases: true, profile: &enabledProfile, children: child.Default(), commandCenter: enabledCommandCenter, staff: nil, skills: &enabledSkills, absent: []string{staff.GroupName}},
		{name: "skills switched off", memory: true, goals: true, smarthome: true, ambient: true, meetings: true, purchases: true, profile: &enabledProfile, children: child.Default(), commandCenter: enabledCommandCenter, staff: enabledStaff, skills: &disabledSkills, absent: []string{skills.GroupName}},
		{name: "skills absent", memory: true, goals: true, smarthome: true, ambient: true, meetings: true, purchases: true, profile: &enabledProfile, children: child.Default(), commandCenter: enabledCommandCenter, staff: enabledStaff, skills: nil, absent: []string{skills.GroupName}},
		{name: "all modules", memory: true, goals: true, smarthome: true, ambient: true, meetings: true, purchases: true, profile: &enabledProfile, children: child.Default(), commandCenter: enabledCommandCenter, staff: enabledStaff, skills: &enabledSkills},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := appconfig.Default()
			cfg.Memory.Enabled = tc.memory
			cfg.Goals.Enabled = tc.goals
			cfg.SmartHome.Enabled = tc.smarthome
			cfg.Ambient.Enabled = tc.ambient
			cfg.Meetings.Enabled = tc.meetings
			cfg.Purchases.Enabled = tc.purchases
			cfg.Profile = tc.profile
			cfg.Children = tc.children
			cfg.CommandCenter = tc.commandCenter
			cfg.Staff = tc.staff
			cfg.Skills = tc.skills

			got := groupNames(enabledOperationCatalogs(&cfg))
			want := slices.DeleteFunc(groupNames(operationCatalogs()), func(name string) bool { return slices.Contains(tc.absent, name) })

			if strings.Join(got, ",") != strings.Join(want, ",") {
				t.Errorf("groups = %v, want %v", got, want)
			}
		})
	}
}

func TestADisabledProfileLeavesNoToolAndNoDescriptionLine(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		profile bool
	}{
		{name: "profile disabled"},
		{name: "profile enabled", profile: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := appconfig.Default()
			cfg.Memory.Enabled = true
			cfg.Profile = nil
			if tc.profile {
				enabled := profile.Default()
				cfg.Profile = &enabled
			}
			db := operationtest.OpenDatabase(t, memory.Schema(), profile.Schema())
			memoryOperations, err := memory.NewOperations(&memory.OperationDeps{Service: memorytest.NewRig(t, db).Service, Scopes: memorytest.PersonaScopes()})
			if err != nil {
				t.Fatalf("memory.NewOperations: %v", err)
			}
			bindings := memoryOperations.Bindings()
			if tc.profile {
				profileOperations, err := profile.NewOperations(&profile.OperationDeps{Service: profiletest.NewRig(t, db).Service})
				if err != nil {
					t.Fatalf("profile.NewOperations: %v", err)
				}
				bindings = append(bindings, profileOperations.Bindings()...)
			}
			catalogs := enabledOperationCatalogs(&cfg)
			catalogs = onlyGroups(catalogs, memory.GroupName, profile.GroupName)
			rig := operationtest.NewRig(t, &operationtest.Options{
				DB: db, Catalogs: catalogs, Bindings: func(*operationtest.Stubs) []operation.Binding { return bindings },
				WithDiscovery: true,
			})

			var profileTools int
			for _, registration := range rig.Registry.Tools() {
				if strings.HasPrefix(registration.Definition.Name, "aura_profile_") {
					profileTools++
				}
			}
			description, err := rig.Discovery.Describe(&operation.DescriptionInput{
				Turn: operation.Turn{Origin: turn.OriginTerminal, Kind: operation.TurnAttended}, Search: true,
			})
			if err != nil {
				t.Fatalf("Describe: %v", err)
			}

			if !strings.Contains(description, "- memory: ") {
				t.Errorf("the description lacks the memory group:\n%s", description)
			}
			if got := strings.Contains(description, "- profile: "); got != tc.profile {
				t.Errorf("the description lists the profile group = %t, want %t:\n%s", got, tc.profile, description)
			}
			if want := map[bool]int{false: 0, true: 10}[tc.profile]; profileTools != want {
				t.Errorf("profile tools = %d, want %d", profileTools, want)
			}
		})
	}
}

func onlyGroups(catalogs []operation.Catalog, names ...string) []operation.Catalog {
	return slices.DeleteFunc(slices.Clone(catalogs), func(catalog operation.Catalog) bool {
		return !slices.Contains(names, catalog.Group.Name)
	})
}

func TestAPersonaMayListAModuleToolWhileTheModuleIsDisabled(t *testing.T) {
	t.Parallel()
	cfg := appconfig.Default()
	cfg.Profile = nil
	cfg.Memory.Enabled = false
	cfg.Children = nil

	names := personaToolNames()

	for _, want := range []string{"aura_profile_accept", "aura_profile_list", "aura_profile_set", "aura_memory_inspect", "aura_memory_search", "aura_memory_forget", "aura_children_list", "aura_children_show", "aura_children_cancel", "aura_center_status", "aura_center_log", "aura_center_cancel", "aura_staff_delegate", "aura_staff_message"} {
		if !slices.Contains(names, want) {
			t.Errorf("the persona tool names lack %s, so a persona that lists it would stop validating when the module is switched off", want)
		}
	}
	for _, forbidden := range []string{"aura_handoff_release", "aura_handoff_reply", "aura_broadcast_reconcile", "aura_center_steer"} {
		if slices.Contains(names, forbidden) {
			t.Errorf("the persona tool names hold an owner-only tool %s", forbidden)
		}
	}
}

func TestDefaultConfigEnablesStaffDelegationAndHidesDirectChildTools(t *testing.T) {
	t.Parallel()
	cfg := appconfig.Default()
	if !operationGroupEnabled(&cfg, staff.GroupName) {
		t.Fatal("default config must enable staff delegation group")
	}
	if !operationGroupEnabled(&cfg, child.GroupName) {
		t.Fatal("default config must keep child engine operations enabled for worktree harvest and inspection")
	}

	exposeDirect := !operationGroupEnabled(&cfg, staff.GroupName)
	if exposeDirect {
		t.Fatal("direct spawn_child tools must be hidden when staff delegation is enabled")
	}
	cfg.Staff.Enabled = false
	if operationGroupEnabled(&cfg, staff.GroupName) {
		t.Fatal("explicit staff.enabled=false must disable staff group")
	}
	if operationGroupEnabled(&cfg, staff.GroupName) || !operationGroupEnabled(&cfg, child.GroupName) {
		t.Fatal("explicit staff.enabled=false with children.enabled=true must restore direct child tools fallback")
	}
}

func TestSmartHomeToolsDynamicallyHiddenWhenDisconnectedAndExposedOnConnect(t *testing.T) {
	t.Parallel()
	db := operationtest.OpenDatabase(t, smarthome.Schema())
	stubBridge := &rulesSmartHomeBridge{entities: map[string]smarthome.EntitySnapshot{}}
	mod, err := smarthome.New(&smarthome.ModuleDeps{
		Config: smarthome.Default(),
		DB:     db,
		BridgeFactory: func(smarthome.Config) (smarthome.HomeBridge, error) {
			return stubBridge, nil
		},
	})
	if err != nil {
		t.Fatalf("smarthome.New: %v", err)
	}
	if len(mod.Behaviors()) != 0 {
		t.Fatalf("expected 0 behaviors when smarthome is disabled, got %v", mod.Behaviors())
	}
	rig := operationtest.NewRig(t, &operationtest.Options{
		DB:       db,
		Catalogs: []operation.Catalog{smarthome.Catalog()},
		Bindings: func(*operationtest.Stubs) []operation.Binding { return mod.Bindings() },
	})
	disc, err := operation.NewDiscovery(&operation.DiscoveryDeps{
		Registry: rig.Registry,
		DynamicBehaviors: func() []operation.Behavior {
			return mod.Behaviors()
		},
		Available: func(d *operation.Descriptor) bool {
			if d != nil && strings.HasPrefix(d.ID, smarthome.GroupName+".") {
				return mod.Service().CanUseTools()
			}
			return true
		},
	})
	if err != nil {
		t.Fatalf("NewDiscovery: %v", err)
	}

	descOff, err := disc.Describe(&operation.DescriptionInput{
		Turn: operation.Turn{Origin: turn.OriginTerminal, Kind: operation.TurnAttended}, Search: true,
	})
	if err != nil {
		t.Fatalf("Describe(off): %v", err)
	}
	if strings.Contains(descOff, "- home: ") {
		t.Fatalf("expected home group hidden while disconnected/disabled, got:\n%s", descOff)
	}

	connectedCfg := smarthome.Default()
	connectedCfg.Enabled = true
	connectedCfg.BaseURL = "http://127.0.0.1:8123"
	if err := mod.ApplyConfig(t.Context(), &connectedCfg); err != nil {
		t.Fatalf("ApplyConfig(connected): %v", err)
	}
	if len(mod.Behaviors()) != 1 {
		t.Fatalf("expected 1 behavior after hot connect, got %v", mod.Behaviors())
	}
	descOn, err := disc.Describe(&operation.DescriptionInput{
		Turn: operation.Turn{Origin: turn.OriginTerminal, Kind: operation.TurnAttended}, Search: true,
	})
	if err != nil {
		t.Fatalf("Describe(on): %v", err)
	}
	if !strings.Contains(descOn, "- home: ") || !strings.Contains(descOn, "# Running on its own") {
		t.Fatalf("expected home group and behavior immediately after hot connect, got:\n%s", descOn)
	}
}
