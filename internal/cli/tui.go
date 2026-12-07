package cli

import (
	"fmt"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"squid-os/internal/app"
	"squid-os/internal/config"
	"squid-os/internal/localinput"
	runtimeconfig "squid-os/internal/runtime"
)

type TUIOptions struct {
	Prompt, SessionName, Model, WorkingDir, AgentName, AgentSystem, ActiveSkill, SaveName, AuthMode string
	MemoryNamespace, MemoryInstructions                                                             string
	Thinking                                                                                        *bool
	InputInstance                                                                                   string
	ToolNames, SkillNames, CallableAgentNames                                                       []string
	Limits                                                                                          LimitOptions
	thinking                                                                                        bool
	noSave                                                                                          bool
}

type tuiCmd struct {
	execute func(*TUIOptions) error
}

var _ Command[TUIOptions] = tuiCmd{}

func (tuiCmd) Spec() CommandSpec {
	return CommandSpec{
		Use:      "tui [agent]",
		Short:    "Start interactive mode",
		Args:     cobra.MaximumNArgs(1),
		Runnable: true,
		ValidArgs: func(_ *cobra.Command, _ []string, prefix string) ([]string, cobra.ShellCompDirective) {
			return flagAgents(prefix), cobra.ShellCompDirectiveNoFileComp
		},
	}
}

func (tuiCmd) Flags(f *pflag.FlagSet) *TUIOptions {
	o := &TUIOptions{}
	f.StringVarP(&o.Prompt, "prompt", "p", "", "prefill the input textarea")
	f.StringVar(&o.SessionName, "session", "", "open a saved session")
	f.StringVar(&o.Model, "model", "", "override model (provider/model)")
	f.BoolVar(&o.thinking, "thinking", false, "override thinking mode")
	f.StringVar(&o.WorkingDir, "working-dir", "", "set the working directory")
	f.StringVar(&o.AgentName, "agent", "", "select the root agent")
	f.StringVar(&o.AgentSystem, "system", "", "override agent system instructions")
	f.StringSliceVar(&o.ToolNames, "tools", nil, "available tool names")
	f.StringSliceVar(&o.SkillNames, "skills", nil, "available skill names")
	f.StringVar(&o.ActiveSkill, "skill", "", "active skill")
	f.StringVar(&o.AuthMode, "auth-mode", "", "authorization mode")
	f.StringSliceVar(&o.CallableAgentNames, "agents", nil, "callable agent names")
	f.StringVar(&o.MemoryNamespace, "memory-namespace", "", "memory namespace")
	f.StringVar(&o.MemoryInstructions, "memory-instructions", "", "memory instructions")
	f.StringVar(&o.InputInstance, "input-instance", "", "local input gateway instance ID (socket identity)")
	f.BoolVar(&o.noSave, "no-save", false, "do not save this session (deleted on next startup)")
	f.StringVar(&o.SaveName, "save-name", "", "autosaved session name")
	f.IntVar(&o.Limits.MaxSteps, "max-steps", 0, "maximum loop steps")
	f.IntVar(&o.Limits.MaxTools, "max-tools", 0, "maximum tool executions")
	f.StringVar(&o.Limits.MaxTime, "max-time", "", "maximum duration")
	f.IntVar(&o.Limits.MaxToolResultTokens, "max-tool-result-tokens", 0, "maximum tool result tokens")
	f.IntVar(&o.Limits.MaxAgentDepth, "max-agent-depth", 0, "maximum nested agent depth")
	return o
}

func (tuiCmd) Prepare(cmd *cobra.Command, o *TUIOptions, args []string) error {
	if len(args) == 1 {
		if o.AgentName != "" && o.AgentName != args[0] {
			return fmt.Errorf("positional agent %q conflicts with --agent %q", args[0], o.AgentName)
		}
		o.AgentName = args[0]
	}
	if cmd.Flags().Changed("thinking") {
		o.Thinking = &o.thinking
	}
	if cmd.Flags().Changed("no-save") && cmd.Flags().Changed("session") {
		return fmt.Errorf("--no-save cannot be used with --session")
	}
	o.Limits.MaxAgentDepthSet = cmd.Flags().Changed("max-agent-depth")
	if err := validateTUIAuthMode(o.AuthMode); err != nil {
		return err
	}
	if o.Limits.MaxSteps < 0 || o.Limits.MaxTools < 0 || o.Limits.MaxToolResultTokens < 0 || o.Limits.MaxAgentDepth < 0 {
		return fmt.Errorf("TUI limits cannot be negative")
	}
	return nil
}

func (c tuiCmd) Run(o *TUIOptions, _ CommandIO) error { return c.execute(o) }

func (tuiCmd) Completions() []Completion {
	return []Completion{
		{Flag: "session", Provider: flagSessions}, {Flag: "skill", Provider: flagSkills},
		{Flag: "skills", Provider: flagSkills}, {Flag: "agent", Provider: flagAgents},
		{Flag: "agents", Provider: flagAgents}, {Flag: "tools", Provider: flagTools},
		{Flag: "model", Provider: flagModels}, {Flag: "thinking", Values: []string{"true", "false"}},
		{Flag: "no-save", Values: []string{"true", "false"}},
		{Flag: "auth-mode", Values: []string{"auto", "ask-on-write", "ask-for-all"}},
		{Flag: "memory-namespace", Values: []string{"workspace", "global", "agent"}},
	}
}

func launchTUI(opts *TUIOptions) error {
	cfg, err := loadApplicationConfig()
	if err != nil {
		return err
	}

	// Determine the active session dir (kept for the rework: the replacement
	// pruner in .squid-os/plans/session-id-rework/design.md §5.5 needs it to
	// protect the session being opened).
	activeDir := ""
	if opts.SessionName != "" {
		activeDir = config.RootSessionDir(cfg.paths, opts.SessionName)
	} else if cfg.settings.AutoLoadLastSession && cfg.settings.LastSessionName != "" && opts.AgentName == "" {
		activeDir = config.RootSessionDir(cfg.paths, cfg.settings.LastSessionName)
	}
	_ = activeDir

	// CLEANUP DISABLED (2026-12-04): the flock-probing pruner is O(sessions ×
	// lock probes) and startup is unacceptably slow at ~2000 session dirs.
	// Do NOT re-enable this call — the session-id rework
	// (.squid-os/plans/session-id-rework/design.md §5.5) replaces it with a
	// cheap stat-only rule (keep: has chat.json or .inuse; nuke: otherwise).
	// _, _ = config.RemoveNonPersistentSessions(cfg.paths, activeDir)

	var existing *config.SessionDoc
	sessionName := opts.SessionName

	if opts.AgentName != "" && sessionName != "" {
		return fmt.Errorf("--agent cannot be used with --session")
	}

	if sessionName != "" {
		if err := config.ValidateSessionName(sessionName); err != nil {
			return fmt.Errorf("session name: %w", err)
		}
		doc, err := config.LoadSessionDoc(config.RootSessionDir(cfg.paths, sessionName))
		if err != nil {
			return fmt.Errorf("load session %q: %w", sessionName, err)
		}
		existing = &doc
	} else if opts.AgentName == "" && cfg.settings.AutoLoadLastSession && cfg.settings.LastSessionName != "" {
		// Only autoload last session when no agent is specified
		if doc, err := config.LoadSessionDoc(config.RootSessionDir(cfg.paths, cfg.settings.LastSessionName)); err == nil {
			existing, sessionName = &doc, cfg.settings.LastSessionName
		}
	}

	// Reject bootstrap-changing flags when continuing a session
	if existing != nil {
		if opts.AgentSystem != "" {
			return fmt.Errorf("--system cannot be used when continuing a session")
		}
		if opts.WorkingDir != "" {
			return fmt.Errorf("--working-dir cannot be used when continuing a session")
		}
		if opts.MemoryNamespace != "" {
			return fmt.Errorf("--memory-namespace cannot be used when continuing a session")
		}
		if opts.MemoryInstructions != "" {
			return fmt.Errorf("--memory-instructions cannot be used when continuing a session")
		}
	}

	// --save-name without --session creates a brand-new session with that name.
	// It must never overwrite an existing session directory (including a
	// dangling symlink). Validate the destination before resolving.
	if sessionName == "" && opts.SaveName != "" && existing == nil {
		if err := config.ValidateNewSessionName(cfg.paths, opts.SaveName); err != nil {
			return fmt.Errorf("save-name: %w", err)
		}
	}
	authMode, err := parseOptionalAuthorization(opts.AuthMode)
	if err != nil {
		return err
	}
	resolved, err := runtimeconfig.Resolve(runtimeconfig.Inputs{
		Settings: cfg.settings, Paths: cfg.paths, AgentName: opts.AgentName, ExistingSession: existing,
		SessionName: sessionName, Target: runtimeconfig.TargetInteractive,
		CLI: runtimeconfig.Overrides{
			AgentName: opts.AgentName, Model: opts.Model, Thinking: opts.Thinking,
			WorkingDir: opts.WorkingDir, AgentSystem: opts.AgentSystem, ToolNames: opts.ToolNames,
			SkillNames: opts.SkillNames, ActiveSkill: opts.ActiveSkill, CallableAgentNames: opts.CallableAgentNames,
			NoSave: opts.noSave, SaveName: opts.SaveName, AuthMode: authMode,
			MemoryNamespace: opts.MemoryNamespace, MemoryInstructions: opts.MemoryInstructions,
			MaxSteps: opts.Limits.MaxSteps, MaxTools: opts.Limits.MaxTools, MaxTime: opts.Limits.MaxTime,
			MaxToolResultTokens: opts.Limits.MaxToolResultTokens, MaxAgentDepth: opts.Limits.MaxAgentDepth,
			MaxAgentDepthSet: opts.Limits.MaxAgentDepthSet,
		},
	})
	if err != nil {
		return err
	}
	runtimeconfig.ApplyToExistingSession(existing, resolved.Config)
	request := runtimeconfig.SessionRequest{Paths: cfg.paths, Endpoints: cfg.endpoints, Config: resolved.Config, Catalog: resolved.Catalog, ExistingSession: existing, SessionName: sessionName, Prompt: opts.Prompt}
	if sessionName != "" {
		cfg.settings.LastSessionName = sessionName
	}
	model, err := app.New(app.StartupOptions{Session: request, Settings: cfg.settings, History: cfg.history})
	if err != nil {
		return fmt.Errorf("start TUI: %w", err)
	}

	defer model.CloseSessions()

	// Local input gateway (design §5): private socket bridging external
	// submissions into the shared coordinator. Published only after binding.
	var inputServer *localinput.Server
	program := tea.NewProgram(model, tea.WithAltScreen(), tea.WithMouseCellMotion())
	// Voice speaking indicator (task 1.6): the coordinator's speaking hook
	// posts into the Bubble Tea loop now that the program exists. The model
	// was built with a nil-program coordinator; this replaces it in place so
	// the live narrator keeps its group state.
	model.WireVoiceSpeaking(program)
	defer model.CloseVoice()
	if opts.InputInstance != "" {
		// The socket Admit callback runs on a server goroutine; it hands idle
		// deliveries to the UI loop via program.Send (thread-safe). Binding
		// fails before Run, so no running program needs releasing.
		inputServer, err = model.StartLocalInputServer(opts.InputInstance, program.Send)
		if err != nil {
			return fmt.Errorf("input gateway: %w", err)
		}
	}
	if _, err := program.Run(); err != nil {
		if inputServer != nil {
			inputServer.Close()
		}
		return fmt.Errorf("TUI error: %w", err)
	}
	if inputServer != nil {
		inputServer.Close()
	}
	return nil
}
