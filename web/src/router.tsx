import {
  createRootRoute,
  createRoute,
  createRouter,
  lazyRouteComponent,
  Navigate,
  Outlet,
  redirect,
} from "@tanstack/react-router";
import { lazy, Suspense } from "react";
import { Button } from "@/components/ui/button";
import { QueryError } from "@/components/ui/query-error";
import { ToastProvider } from "@/components/ui/toast";
import { sections } from "@/components/nav";
import { useT } from "@/i18n";
import { basepath, isUnauthenticated } from "@/lib/api";
import { bootBrand, loginInfoQuery } from "@/lib/instance";
import { validatePaging, type PagingSearch } from "@/lib/paging";
import { validateSort, type SortSearch } from "@/screens/users/sort";
import { goToSignIn, meQuery, queryClient, setSignedOutHandler } from "@/lib/session";
import { validateHealthSearch } from "@/screens/health/tabs";
import { validateUpdatesSearch } from "@/screens/updates/tabs";
import { upgradeNodeLink, validateNodeSearch } from "@/screens/node/tabs";
import { validateReachSearch } from "@/screens/reachability/search";
import { validateNewProfileSearch, validateProfileSearch, validateProfilesSearch } from "@/screens/profiles/search";
import { validateDnsSearch } from "@/screens/dns/tabs";
import { dnsLinkOf, validateSubsSearch } from "@/screens/subscriptions/tabs";
import { validateAiSearch } from "@/screens/ai/tabs";
import { validateIntegrationsSearch } from "@/screens/integrations/tabs";

// Every screen is its own chunk: the first paint only needs the router, the session check and the
// chunk of the screen it lands on (sign-in, or the shell and the section).
// The mark (and the badge inside it) is not worth the first load: the two screens that show it fetch it when they appear.
const AnimatedMark = lazy(() => import("@/components/brand").then((m) => ({ default: m.AnimatedMark })));
const SectionScreen = lazy(() => import("@/screens/section").then((m) => ({ default: m.SectionScreen })));

const root = createRootRoute({
  // The brand (wordmark, logo, default accent and language) is public: apply it before the first screen so
  // the sign-in page never flashes the built-in one. Never throws; an unreachable panel keeps the defaults.
  beforeLoad: () => bootBrand(),
  component: () => (
    <ToastProvider>
      <Outlet />
    </ToastProvider>
  ),
  notFoundComponent: () => <Navigate to="/" replace />,
});

/** Login and setup make no sense with a live session: send the admin home. */
async function leaveIfSignedIn() {
  try {
    await queryClient.ensureQueryData(meQuery);
  } catch {
    return; // not signed in (or panel unreachable): stay on the page
  }
  throw redirect({ to: "/" });
}

const login = createRoute({
  getParentRoute: () => root,
  path: "/login",
  beforeLoad: leaveIfSignedIn,
  component: lazyRouteComponent(() => import("@/screens/login"), "LoginScreen"),
});
const setup = createRoute({
  getParentRoute: () => root,
  path: "/setup",
  beforeLoad: async () => {
    await leaveIfSignedIn();
    // Setup is for the very first admin: once one exists the link is dead, go to sign-in.
    let open = true;
    try {
      open = (await queryClient.ensureQueryData(loginInfoQuery)).setupOpen;
    } catch {
      // panel unreachable: show the page, its own calls report the failure
    }
    if (!open) throw redirect({ to: "/login" });
  },
  component: lazyRouteComponent(() => import("@/screens/setup"), "SetupScreen"),
});
const recover = createRoute({
  getParentRoute: () => root,
  path: "/recover",
  beforeLoad: leaveIfSignedIn,
  component: lazyRouteComponent(() => import("@/screens/recover"), "RecoverScreen"),
});

// Development only: every UI primitive on one page (vite drops this branch from production builds).
const devKit = import.meta.env.DEV
  ? createRoute({
      getParentRoute: () => root,
      path: "/dev-kit",
      component: lazyRouteComponent(() => import("@/screens/dev-kit")),
    })
  : null;

// Everything else needs a session; Me() decides.
const app = createRoute({
  getParentRoute: () => root,
  id: "app",
  beforeLoad: async () => {
    try {
      await queryClient.ensureQueryData(meQuery);
    } catch (e) {
      if (isUnauthenticated(e)) throw redirect({ to: "/login" });
      throw e;
    }
  },
  component: lazyRouteComponent(() => import("@/screens/shell"), "Shell"),
  pendingComponent: Loading,
  errorComponent: GuardError,
});

// "?add=1" opens the add-node window once (the end of the setup wizard); the Overview drops it at once.
const overview = createRoute({
  getParentRoute: () => app,
  path: "/",
  validateSearch: (s: Record<string, unknown>): { add?: 1 } => (s.add === 1 || s.add === "1" || s.add === true ? { add: 1 } : {}),
  component: lazyRouteComponent(() => import("@/screens/overview"), "OverviewScreen"),
});

const nodes = createRoute({
  getParentRoute: () => app,
  path: "/nodes",
  // ?view=ways is the ways out of the country (the owner's), ?view=map the fleet map, ?view=load the fleet's load, ?view=checks the fleet's checks, ?focus=<node id> the node the map selects and centres
  validateSearch: (s: Record<string, unknown>): { view?: "ways" | "map" | "load" | "checks"; focus?: string } => ({
    ...(s.view === "ways" || s.view === "map" || s.view === "load" || s.view === "checks" ? { view: s.view } : {}),
    ...(typeof s.focus === "string" && /^[\w-]{1,64}$/.test(s.focus) ? { focus: s.focus } : {}),
  }),
  component: lazyRouteComponent(() => import("@/screens/nodes"), "NodesScreen"),
});
const node = createRoute({
  getParentRoute: () => app,
  path: "/nodes/$id",
  validateSearch: validateNodeSearch,
  // a link made for the old tabs (Settings, Users, Logs, Journal, Events) is replaced by the one for the new tab
  beforeLoad: ({ location, params }) => {
    const up = upgradeNodeLink(location.search as Record<string, unknown>, location.hash);
    if (up) throw redirect({ to: "/nodes/$id", params, search: up.search, hash: up.hash || undefined, replace: true });
  },
  component: lazyRouteComponent(() => import("@/screens/node"), "NodeScreen"),
});

// "?create" opens the create-user dialog (the palette's "Create user" action uses it); "?group=<id>" lists one group's users
// (the profile page links to it). "?tab=groups" is the Groups tab, where "?group=<id>" opens that group.
// "?sort=traffic&desc=1" is the order of the people list.
const users = createRoute({
  getParentRoute: () => app,
  path: "/users",
  validateSearch: (s: Record<string, unknown>): { create?: true; group?: string; tab?: "groups" } & PagingSearch & SortSearch => ({
    ...(s.create === true || s.create === "true" || s.create === "1" ? { create: true as const } : {}),
    ...(typeof s.group === "string" && s.group !== "" ? { group: s.group } : {}),
    ...(s.tab === "groups" ? { tab: "groups" as const } : { ...validatePaging(s), ...validateSort(s) }),
  }),
  // a link made for the group's old window ("?tab=groups&group=<id>") goes to the group's page
  beforeLoad: ({ search }) => {
    if (search.tab === "groups" && search.group) throw redirect({ to: "/users/groups/$id", params: { id: search.group }, replace: true });
  },
  component: lazyRouteComponent(() => import("@/screens/users"), "UsersScreen"),
});
// The page of a group; "?tab=access|settings" is its tab (the people are the first), "?page=" and "?size=" page its people.
const group = createRoute({
  getParentRoute: () => app,
  path: "/users/groups/$id",
  validateSearch: (s: Record<string, unknown>): { tab?: "access" | "settings" } & PagingSearch => ({
    ...(s.tab === "access" || s.tab === "settings" ? { tab: s.tab } : {}),
    ...validatePaging(s),
  }),
  component: lazyRouteComponent(() => import("@/screens/users"), "GroupScreen"),
});
// The owner's broadcast to people (Telegram and the app); a static path, so it wins over /users/$id.
const broadcast = createRoute({
  getParentRoute: () => app,
  path: "/users/broadcast",
  component: lazyRouteComponent(() => import("@/screens/users"), "BroadcastScreen"),
});
// "?add=device" opens "Add device" (the link window sends the owner here when self-service is off); "?tab=" is the tab of the page
// (the Overview has none), and "#client-logs" lands on the Logs tab.
const userTabs = ["devices", "access", "logs", "notify", "settings"] as const;
const user = createRoute({
  getParentRoute: () => app,
  path: "/users/$id",
  validateSearch: (s: Record<string, unknown>): { add?: "device"; tab?: (typeof userTabs)[number] } => ({
    ...(s.add === "device" ? { add: "device" as const } : {}),
    ...(userTabs.includes(s.tab as never) ? { tab: s.tab as (typeof userTabs)[number] } : {}),
  }),
  component: lazyRouteComponent(() => import("@/screens/users"), "UserScreen"),
});
// One router of a person: what it said of itself.
const userRouter = createRoute({
  getParentRoute: () => app,
  path: "/users/$id/routers/$device",
  component: lazyRouteComponent(() => import("@/screens/users"), "RouterScreen"),
});

// The Telegram proxy had a tab of its own; its profiles are the MTProto ones of Profiles, its people on their own pages.
const telegramProxy = createRoute({
  getParentRoute: () => app,
  path: "/telegram",
  beforeLoad: () => {
    throw redirect({ to: "/profiles", search: { protocol: "mtproto" }, replace: true });
  },
});

const profiles = createRoute({
  getParentRoute: () => app,
  path: "/profiles",
  validateSearch: validateProfilesSearch,
  component: lazyRouteComponent(() => import("@/screens/profiles"), "ProfilesScreen"),
});
// "?node=<id>": made from that node's page; the new profile goes on it and the wizard returns there. "?protocol=": skips the task, the settings step.
const profileNew = createRoute({
  getParentRoute: () => app,
  path: "/profiles/new",
  validateSearch: validateNewProfileSearch,
  component: lazyRouteComponent(() => import("@/screens/profiles"), "ProfileNewScreen"),
});
const profile = createRoute({
  getParentRoute: () => app,
  path: "/profiles/$id",
  validateSearch: validateProfileSearch,
  component: lazyRouteComponent(() => import("@/screens/profiles"), "ProfileEditorScreen"),
});

const subscriptions = createRoute({
  getParentRoute: () => app,
  path: "/subscriptions",
  validateSearch: validateSubsSearch,
  // the DNS presets were a tab here ("?tab=dns"): an old link goes to their section
  beforeLoad: ({ location }) => {
    const search = dnsLinkOf(location.search as Record<string, unknown>);
    if (search) throw redirect({ to: "/dns", search, hash: location.hash || undefined, replace: true });
  },
  component: lazyRouteComponent(() => import("@/screens/subscriptions"), "SubscriptionsScreen"),
});

// The DNS presets and the ad blocking of the node resolver; "?tab=" is the open tab (the presets are the first).
const dns = createRoute({
  getParentRoute: () => app,
  path: "/dns",
  validateSearch: validateDnsSearch,
  component: lazyRouteComponent(() => import("@/screens/dns"), "DnsScreen"),
});

// The library of decoy sites and one site of it ("builtin" and "panel_dir" are its two built-in entries).
const decoys = createRoute({
  getParentRoute: () => app,
  path: "/decoys",
  component: lazyRouteComponent(() => import("@/screens/decoys"), "DecoysScreen"),
});
const decoy = createRoute({
  getParentRoute: () => app,
  path: "/decoys/$id",
  component: lazyRouteComponent(() => import("@/screens/decoys"), "DecoySiteScreen"),
});

// Settings has sub-pages (/settings/interface, ...); the sections without a backend yet are one calm screen each.
const settings = createRoute({
  getParentRoute: () => app,
  path: "/settings",
  component: lazyRouteComponent(() => import("@/screens/settings"), "SettingsLayout"),
});
const settingsIndex = createRoute({
  getParentRoute: () => settings,
  path: "/",
  component: lazyRouteComponent(() => import("@/screens/settings"), "SettingsIndex"),
});
const settingsPage = createRoute({
  getParentRoute: () => settings,
  path: "$section",
  // the audit log's place (`before`, `size`) and the backups' page
  validateSearch: validatePaging,
  component: lazyRouteComponent(() => import("@/screens/settings"), "SettingsPage"),
});

const health = createRoute({
  getParentRoute: () => app,
  path: "/health",
  validateSearch: validateHealthSearch,
  component: lazyRouteComponent(() => import("@/screens/health"), "HealthScreen"),
});

// Reachability from a country: the sources, the verdict of every node and its week, the country_blocked alerts.
const reachability = createRoute({
  getParentRoute: () => app,
  path: "/reachability",
  // the source open in the Sources section, so a reload or a link keeps it
  validateSearch: validateReachSearch,
  component: lazyRouteComponent(() => import("@/screens/reachability"), "ReachabilityScreen"),
});

const updates = createRoute({
  getParentRoute: () => app,
  path: "/updates",
  // the open tab (the node agents, or the servers' operating system), so a reload or a link keeps it
  validateSearch: validateUpdatesSearch,
  component: lazyRouteComponent(() => import("@/screens/updates"), "UpdatesScreen"),
});

const ai = createRoute({
  getParentRoute: () => app,
  path: "/ai",
  // the tab, and the page of the approvals history
  validateSearch: validateAiSearch,
  component: lazyRouteComponent(() => import("@/screens/ai"), "AiScreen"),
});

const integrations = createRoute({
  getParentRoute: () => app,
  path: "/integrations",
  // the tab (what to create outside, Telegram) and the row whose details are open
  validateSearch: validateIntegrationsSearch,
  component: lazyRouteComponent(() => import("@/screens/integrations"), "IntegrationsScreen"),
});

const built = new Set(["overview", "nodes", "users", "profiles", "subscriptions", "dns", "decoys", "health", "reachability", "updates", "ai", "integrations", "settings"]);
const placeholderRoutes = sections
  .filter((s) => !built.has(s.id))
  .map((s) => createRoute({ getParentRoute: () => app, path: s.to, component: () => <SectionScreen id={s.id} /> }));

const routeTree = root.addChildren([
  login,
  setup,
  recover,
  ...(devKit ? [devKit] : []),
  app.addChildren([
    overview,
    nodes,
    node,
    users,
    group,
    broadcast,
    user,
    userRouter,
    telegramProxy,
    profiles,
    profileNew,
    profile,
    subscriptions,
    dns,
    decoys,
    decoy,
    health,
    reachability,
    updates,
    ai,
    integrations,
    ...placeholderRoutes,
    settings.addChildren([settingsIndex, settingsPage]),
  ]),
]);

/** One screen that fails leaves the menu and the rest of the admin in place; going elsewhere or "Try again" draws it anew. */
function ScreenError({ error, reset }: { error: unknown; reset: () => void }) {
  return <QueryError error={error} onRetry={reset} />;
}

export const router = createRouter({ routeTree, basepath, defaultErrorComponent: ScreenError });

// A poll that finds the session gone (expired, ended from another device) lands on the sign-in screen.
setSignedOutHandler(() => {
  const path = router.state.location.pathname;
  if (path.endsWith("/login") || path.endsWith("/setup") || path.endsWith("/recover")) return;
  goToSignIn();
});

declare module "@tanstack/react-router" {
  interface Register {
    router: typeof router;
  }
}

/** The lazy mark in a box of its own size, so nothing jumps when it arrives. */
function Mark({ size, mode }: { size: number; mode: "intro" | "loading" }) {
  return (
    <span aria-hidden className="block flex-none" style={{ width: size, height: size }}>
      <Suspense fallback={null}>
        <AnimatedMark size={size} mode={mode} />
      </Suspense>
    </span>
  );
}

function Loading() {
  const t = useT();
  return (
    <div role="status" className="flex flex-col items-center gap-3 p-16 text-muted">
      <Mark size={56} mode="loading" />
      <p>{t("common.loading")}</p>
    </div>
  );
}

function GuardError({ reset }: { reset: () => void }) {
  const t = useT();
  return (
    <div className="mx-auto flex max-w-sm flex-col items-center gap-4 px-4 py-24 text-center">
      <Mark size={72} mode="intro" />
      <p className="text-[22px] font-extrabold tracking-[-0.03em]">{t("err.guard")}</p>
      <p className="text-[13px] text-muted">{t("err.network")}</p>
      <Button variant="primary" size="lg" onClick={reset}>
        {t("common.retry")}
      </Button>
    </div>
  );
}
