// Package discordgw implements core.Discord on top of discordgo. It is the
// only package that imports discordgo.
//
// The HTTP client and the websocket dialer are discordgo's defaults, which
// read the standard proxy environment variables. Do not replace them with
// ones that ignore the environment: the plugin only reaches Discord through
// the sandbox proxy. No voice, no UDP.
package discordgw

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/NotCavnfox/holyarrs-discord/internal/core"
)

const (
	// handlerTimeout stays inside the 15 minutes an interaction token lives.
	handlerTimeout = 14 * time.Minute
	failTimeout    = 10 * time.Second
	// closeWait is how long Close waits for running interactions.
	closeWait = 2 * time.Second

	failText   = "Something went wrong."
	refuseText = "Only server admins can use this command."
)

var _ core.Discord = (*Gateway)(nil)

// Gateway is the Discord adapter.
type Gateway struct {
	token       string // bare token, kept only to scrub it from errors
	guildID     string
	adminRoleID string
	log         *slog.Logger
	s           *discordgo.Session

	mu       sync.Mutex
	opened   bool
	closed   bool
	appID    string
	base     context.Context
	cancel   context.CancelFunc
	routes   map[string]route
	router   core.InteractionHandler
	unhandle func()

	// notify tells the caller something failed; replaced in tests.
	notify func(in *core.Interaction, text string)
	wg     sync.WaitGroup
}

// New builds the adapter. It does not connect; Open does.
func New(token, guildID, adminRoleID string, log *slog.Logger) (*Gateway, error) {
	token = strings.TrimSpace(token)
	if rest, ok := strings.CutPrefix(token+" ", "Bot "); ok {
		token = strings.TrimSpace(rest)
	}
	if token == "" {
		return nil, errors.New("discord: bot token is empty")
	}
	if guildID == "" {
		return nil, errors.New("discord: guild id is empty")
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	s, err := discordgo.New("Bot " + token)
	if err != nil {
		return nil, scrub(fmt.Errorf("discord: new session: %w", err), token)
	}
	// Slash commands and buttons arrive without any privileged intent.
	s.Identify.Intents = discordgo.IntentsGuilds
	g := &Gateway{token: token, guildID: guildID, adminRoleID: adminRoleID, log: log, s: s}
	g.notify = g.notifyFailure
	return g, nil
}

// Open connects, registers the guild commands and starts routing.
func (g *Gateway) Open(ctx context.Context, cmds []core.Command, router core.InteractionHandler) error {
	routes, err := buildRoutes(cmds)
	if err != nil {
		return fmt.Errorf("discord: %w", err)
	}
	appCmds, err := toCommands(cmds, g.adminRoleID != "")
	if err != nil {
		return fmt.Errorf("discord: %w", err)
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return errors.New("discord: gateway is closed")
	}
	if g.opened {
		return errors.New("discord: gateway is already open")
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	g.base, g.cancel = context.WithCancel(ctx)
	g.routes = routes
	g.router = router
	g.unhandle = g.s.AddHandler(func(_ *discordgo.Session, ic *discordgo.InteractionCreate) {
		if ic != nil && ic.Interaction != nil {
			g.dispatch(ic.Interaction)
		}
	})

	fail := func(op string, err error) error {
		g.unhandle()
		g.cancel()
		_ = g.s.Close()
		return scrub(mapError(op, err), g.token)
	}
	// discordgo's Open takes no context and can wait over a minute on a slow
	// network, so a stop must not have to wait for it.
	opened := make(chan error, 1)
	go func() { opened <- g.s.Open() }()
	select {
	case err := <-opened:
		if err != nil {
			return fail("connect", err)
		}
	case <-ctx.Done():
		g.unhandle()
		g.cancel()
		go func() {
			if <-opened == nil {
				_ = g.s.Close()
			}
		}()
		return ctx.Err()
	}
	// The application id comes from READY. It equals the bot's user id only on
	// applications made after 2019, so the user id is just the fallback.
	appID := appIDFrom(g.s.State)
	if appID == "" {
		u, err := g.s.User("@me", discordgo.WithContext(ctx))
		if err != nil {
			return fail("read bot user", err)
		}
		appID = u.ID
	}
	g.appID = appID
	if _, err := g.s.ApplicationCommandBulkOverwrite(appID, g.guildID, appCmds, discordgo.WithContext(ctx)); err != nil {
		return fail("register commands", err)
	}
	g.opened = true
	g.log.Info("discord connected", "commands", len(appCmds))
	return nil
}

// Close stops routing and disconnects. Safe to call more than once and
// before Open.
func (g *Gateway) Close() error {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return nil
	}
	g.closed = true
	if g.cancel != nil {
		g.cancel() // no new interactions are taken from here on
	}
	wasOpen := g.opened
	g.opened = false
	unhandle := g.unhandle
	g.mu.Unlock()
	if !wasOpen {
		return nil
	}
	if unhandle != nil {
		unhandle()
	}
	// Let interactions already running send their reply, within reason:
	// HolyArrs kills the plugin 5 s after SIGTERM. The lock is not held
	// here, because replying takes it.
	g.waitHandlers(closeWait)
	if err := g.s.Close(); err != nil {
		return scrub(fmt.Errorf("discord close: %w", err), g.token)
	}
	return nil
}

// dispatch routes one interaction to its handler in a new goroutine.
func (g *Gateway) dispatch(i *discordgo.Interaction) {
	// Commands are registered on one server only, but a bot invited elsewhere
	// still gets button presses from old messages there. Those are ignored.
	if i.GuildID != "" && i.GuildID != g.guildID {
		g.log.Info("interaction from another server ignored")
		return
	}
	in, ok := toInteraction(i, g.adminRoleID)
	if !ok {
		return
	}
	g.mu.Lock()
	base, routes, router := g.base, g.routes, g.router
	g.mu.Unlock()
	if base == nil || base.Err() != nil {
		return
	}

	var handle func(context.Context, *core.Interaction) error
	name := in.Command
	if in.CustomID != "" {
		name = "component " + in.CustomID
		if router == nil {
			g.log.Warn("button press with no router", "custom_id", in.CustomID)
			return
		}
		handle = router
	} else {
		r, found := routes[in.Command]
		if !found {
			g.log.Warn("unknown command", "command", in.Command)
			g.notify(in, failText)
			return
		}
		if r.adminOnly && !in.IsAdmin {
			g.log.Info("admin command refused", "command", in.Command)
			g.notify(in, refuseText)
			return
		}
		handle = r.handle
	}

	g.wg.Add(1)
	go func() {
		defer g.wg.Done()
		// A started interaction is not cut off by a stop: Close waits a little
		// for it, so a /request that HolyArrs accepted still gets its reply.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(base), handlerTimeout)
		defer cancel()
		if err := safely(ctx, handle, in); err != nil {
			g.log.Error("interaction failed", "interaction", name, "err", err)
			g.notify(in, failText)
		}
	}()
}

// appIDFrom returns the application id READY gave, or the bot's user id when
// READY had none. The two are the same only for applications made after 2019.
func appIDFrom(st *discordgo.State) string {
	if st == nil {
		return ""
	}
	if a := st.Application; a != nil && a.ID != "" {
		return a.ID
	}
	if st.User != nil {
		return st.User.ID
	}
	return ""
}

// waitHandlers waits up to d for running interaction handlers.
func (g *Gateway) waitHandlers(d time.Duration) {
	done := make(chan struct{})
	go func() {
		g.wg.Wait()
		close(done)
	}()
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-done:
	case <-t.C:
		g.log.Warn("interactions still running at shutdown", "waited", d)
	}
}

// safely runs a handler and turns a panic into an error.
func safely(ctx context.Context, h func(context.Context, *core.Interaction) error, in *core.Interaction) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v\n%s", r, debug.Stack())
		}
	}()
	return h(ctx, in)
}

// notifyFailure tells the caller privately. If the interaction was already
// answered or deferred, it falls back to a follow-up.
func (g *Gateway) notifyFailure(in *core.Interaction, text string) {
	g.mu.Lock()
	base := g.base
	g.mu.Unlock()
	if base == nil {
		return
	}
	// The handler's context may be the thing that expired, so use a new one.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(base), failTimeout)
	defer cancel()
	m := core.Message{Content: text}
	if err := g.Respond(ctx, in, m, true); err != nil {
		if err := g.FollowUp(ctx, in, m, true); err != nil {
			g.log.Warn("could not tell the caller about a failure", "err", err)
		}
	}
}

func (g *Gateway) Send(ctx context.Context, channelID string, m core.Message) (string, error) {
	msg, err := g.s.ChannelMessageSendComplex(channelID, toSend(m), discordgo.WithContext(ctx))
	if err != nil {
		return "", mapError("send", err)
	}
	return msg.ID, nil
}

func (g *Gateway) Edit(ctx context.Context, channelID, messageID string, m core.Message) error {
	_, err := g.s.ChannelMessageEditComplex(toEdit(channelID, messageID, m), discordgo.WithContext(ctx))
	return mapError("edit", err)
}

func (g *Gateway) Delete(ctx context.Context, channelID, messageID string) error {
	return mapError("delete", g.s.ChannelMessageDelete(channelID, messageID, discordgo.WithContext(ctx)))
}

func (g *Gateway) Pin(ctx context.Context, channelID, messageID string) error {
	return mapError("pin", g.s.ChannelMessagePin(channelID, messageID, discordgo.WithContext(ctx)))
}

func (g *Gateway) DM(ctx context.Context, userID string, m core.Message) error {
	ch, err := g.s.UserChannelCreate(userID, discordgo.WithContext(ctx))
	if err != nil {
		return mapError("open dm", err)
	}
	_, err = g.s.ChannelMessageSendComplex(ch.ID, toSend(m), discordgo.WithContext(ctx))
	return mapError("dm", err)
}

func (g *Gateway) AddRole(ctx context.Context, userID, roleID string) error {
	return mapError("add role", g.s.GuildMemberRoleAdd(g.guildID, userID, roleID, discordgo.WithContext(ctx)))
}

func (g *Gateway) RemoveRole(ctx context.Context, userID, roleID string) error {
	return mapError("remove role", g.s.GuildMemberRoleRemove(g.guildID, userID, roleID, discordgo.WithContext(ctx)))
}

func (g *Gateway) interaction(in *core.Interaction) (*discordgo.Interaction, error) {
	if in == nil || in.ID == "" || in.Token == "" {
		return nil, errors.New("discord: interaction has no id or token")
	}
	g.mu.Lock()
	appID := g.appID
	g.mu.Unlock()
	return fromInteraction(in, appID), nil
}

func (g *Gateway) Respond(ctx context.Context, in *core.Interaction, m core.Message, ephemeral bool) error {
	di, err := g.interaction(in)
	if err != nil {
		return err
	}
	return mapError("respond", g.s.InteractionRespond(di, toResponse(m, ephemeral), discordgo.WithContext(ctx)))
}

func (g *Gateway) Defer(ctx context.Context, in *core.Interaction, ephemeral bool) error {
	di, err := g.interaction(in)
	if err != nil {
		return err
	}
	return mapError("defer", g.s.InteractionRespond(di, toDeferResponse(ephemeral), discordgo.WithContext(ctx)))
}

func (g *Gateway) FollowUp(ctx context.Context, in *core.Interaction, m core.Message, ephemeral bool) error {
	di, err := g.interaction(in)
	if err != nil {
		return err
	}
	if di.AppID == "" {
		return errors.New("discord: follow-up before Open")
	}
	_, err = g.s.FollowupMessageCreate(di, true, toFollowUp(m, ephemeral), discordgo.WithContext(ctx))
	return mapError("follow up", err)
}

func (g *Gateway) Update(ctx context.Context, in *core.Interaction, m core.Message) error {
	di, err := g.interaction(in)
	if err != nil {
		return err
	}
	return mapError("update", g.s.InteractionRespond(di, toUpdateResponse(m), discordgo.WithContext(ctx)))
}
