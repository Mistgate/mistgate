import { ApiError, type Answer } from "./api";
import { dict } from "./i18n";
import { defaultLabel, defaultPane, mainProfile } from "./logic";
import type { AmzActions, AmzState } from "./state";
import type { AwgDevice, Lang, MgData } from "./types";

// What the buttons of the devices do (the keys, and the remove and rename of a link app's device): call the panel, then change
// the page's own copy of the data (the device list, the count) and the section's state, and draw again. The calls are injected
// so a test can use a fake.

export type Api = {
  addDevice(endpoints: string, body: { profile_id: string; platform: string; label: string; route?: string }): Promise<Answer>;
  getConfigs(endpoints: string, id: string): Promise<Answer>;
  rotateKey(endpoints: string, id: string): Promise<Answer>;
  revokeDevice(endpoints: string, id: string): Promise<void>;
  renameDevice(endpoints: string, id: string, label: string): Promise<Answer>;
};

type Deps = {
  data: MgData;
  st: { lang: Lang; amz: AmzState };
  render: () => void;
  api: Api;
  /** Scrolls the element with this id into view (after a draw). */
  reveal: (id: string) => void;
  /** Puts the keyboard on the control with this data-k (after a draw); "a|b" tries each, the first one that is on screen wins. */
  focus?: (key: string) => void;
  /** Presses the control with this data-k (after a draw). */
  press?: (key: string) => void;
  /** The server wants the page password (the cookie is gone or the link was renewed): the page reloads into the lock. */
  locked?: () => void;
  /** A key was fetched or a device added: this device has set something up (the "returning visitor" mark). */
  marked?: () => void;
};

export function amzActions({ data, st, render, api, reveal, focus, press, locked, marked }: Deps): AmzActions {
  const am = () => st.amz;
  const endpoints = () => data.amnezia?.endpoints ?? "";
  const find = (id: string) => data.amnezia?.devices.find((x) => x.id === id);
  /** A plain WireGuard key: shown, renamed and removed at the page's devices address; never made or replaced here. */
  const wg = (id: string) => data.wireguard.find((x) => x.id === id);
  /** A device of a link app (not a key): removed and renamed at the page's devices address. */
  const linkDevice = (id: string) => (find(id) ? undefined : data.devices.find((x) => x.id === id && x.kind !== "shared"));
  /** Where the calls for a device go: an AmneziaVPN key's at the Amnezia address, any other device's at the page's own. */
  const urlFor = (id: string) => (find(id) ? endpoints() : data.devices_endpoint);
  /** The control that opened a row's window (its menu, question or editor): its "more" button. */
  const back = (id: string) => `amz-more-${id}`;

  const fail = (busy: string, e: unknown) => {
    if (e instanceof ApiError && e.code === "locked") return locked?.();
    am().busy = "";
    am().error = e instanceof ApiError ? e.code : "failed";
    am().errorAt = busy;
    am().retryMin = e instanceof ApiError ? Math.ceil(e.retryAfter / 60) : 0;
    render();
  };
  /**
   * Runs one call for a device at `url`; one at a time (a second click while it is in flight does nothing). Without an address
   * (self-service off, the admin's preview) nothing is sent at all: a call to "" would hit the decoy and count as a guess.
   */
  async function run<T>(busy: string, url: string, call: (url: string) => Promise<T>, done: (r: T) => void): Promise<boolean> {
    if (am().busy || !url) return false;
    am().busy = busy;
    am().error = "";
    am().errorAt = "";
    render();
    try {
      done(await call(url));
      am().busy = "";
      render();
      return true;
    } catch (e) {
      fail(busy, e);
      return false;
    }
  }
  /** The device the server describes replaces the page's copy of it. */
  const merge = (id: string, fresh?: AwgDevice) => {
    const list = data.amnezia?.devices;
    const i = list?.findIndex((x) => x.id === id) ?? -1;
    if (list && i >= 0 && fresh) list[i] = fresh;
  };
  /** Configs of a device came: the panel counts them as delivered, so the device is no longer stale. */
  const received = (id: string, r: Answer) => {
    am().configs[id] = r.configs;
    const x = find(id) ?? wg(id);
    if (x) x.stale = false;
    merge(id, r.device && { ...r.device, stale: false });
    marked?.();
  };

  function cancelRename() {
    const r = am().rename;
    am().rename = null;
    am().error = "";
    am().errorAt = "";
    render();
    if (r) focus?.(back(r.id));
  }

  return {
    // the dialog: it shows the form, after "Create" the new device's key, a device's key, or the new key of a stale device;
    // closing it leaves the device in the list and scrolls to it
    add(open, pane) {
      const was = am().created ?? am().renew ?? am().open;
      am().adding = open;
      if (open) am().pane = pane ?? defaultPane(data);
      am().created = null;
      am().renew = null;
      am().open = null;
      am().error = "";
      am().errorAt = "";
      const profiles = data.amnezia?.profiles ?? [];
      if (open && !profiles.some((p) => p.id === am().form.profile)) am().form.profile = mainProfile(profiles);
      if (open) am().form.list = false;
      render();
      if (!open && was) reveal(`amz-row-${was}`);
    },
    pane(pane) {
      am().pane = pane;
      am().created = null; // "Back" from the new key: the device stays in the list, the form is there again
      am().error = "";
      am().errorAt = "";
      render();
    },
    form(patch, draw = false) {
      Object.assign(am().form, patch); // no draw unless asked: it would drop what is being typed
      if (draw) render();
    },
    create() {
      const f = am().form;
      if (!f.profile) return;
      // a device nobody named gets the platform's word ("iPhone", "iPhone 2"), not the server's "ios 1"
      const name = f.label.trim() || defaultLabel(f.platform, data.amnezia?.devices.map((x) => x.label) ?? [], dict[st.lang]);
      void run(
        "add",
        endpoints(),
        (url) => api.addDevice(url, { profile_id: f.profile, platform: f.platform, label: name, route: data.amnezia?.ru_direct ? f.route : "" }),
        (r) => {
          if (!r.device || !data.amnezia) throw new ApiError(0, "failed");
          data.amnezia.devices.push(r.device);
          data.user.devices_used += 1;
          am().configs[r.device.id] = r.configs;
          am().created = r.device.id; // the dialog turns into the key of this device
          f.label = "";
          f.route = ""; // the next key starts from the ordinary one
          marked?.();
        },
      );
    },
    show(id) {
      am().error = "";
      am().errorAt = "";
      am().confirm = null;
      am().menu = null;
      if (id === null || (am().configs[id] && !(wg(id) && am().configs[id]!.length === 0))) { // no server gave a file: "Retry" asks again
        am().open = id;
        return render();
      }
      if (wg(id)) {
        // its window opens at once, with the place of the code kept, and says itself that the file did not come
        if (am().busy || !urlFor(id)) return render(); // the menu it came from closes all the same
        am().open = id;
        void run(id, urlFor(id), (url) => api.getConfigs(url, id), (r) => received(id, r));
        return;
      }
      void run(id, endpoints(), (url) => api.getConfigs(url, id), (r) => received(id, r)).then((ok) => {
        if (ok) am().open = id; // the call failed: nothing to show
        render();
      });
    },
    stale(id) {
      const was = am().stale;
      am().stale = id;
      am().menu = null;
      am().error = "";
      am().errorAt = "";
      render();
      if (!id && was) focus?.(back(was));
    },
    renew(id) {
      const w = wg(id);
      if (w) {
        let opened = false;
        void run(
          `renew:${id}`,
          urlFor(id),
          (url) => api.getConfigs(url, id),
          (r) => {
            received(id, r);
            opened = am().stale === id;
            if (!opened || r.configs.length === 0) w.stale = true; // the person has no new file yet: the row goes on asking
            if (!opened) return; // the window was closed meanwhile: it does not come back and nothing is downloaded
            am().stale = null;
            am().open = id;
          },
          // the file comes at once; with several servers the panel cannot say whose file the device holds, so the person picks it in the window
        ).then((ok) => ok && opened && am().configs[id]?.length === 1 && press?.("wg-dl"));
        return;
      }
      const open = () => {
        am().stale = null;
        am().renew = id;
        am().adding = false;
        render();
      };
      if (am().configs[id] && !find(id)?.stale) return open();
      void run(`renew:${id}`, endpoints(), (url) => api.getConfigs(url, id), (r) => received(id, r)).then((ok) => ok && open());
    },
    node(id, i) {
      am().node[id] = i;
      render();
    },
    ask(c) {
      const was = am().confirm;
      am().confirm = c;
      am().menu = null;
      am().rename = null;
      render();
      // the question is a window that puts the keyboard on its safe answer itself; cancelling gives it back to the control that asked
      if (!c && was) focus?.(back(was.id));
    },
    rotate(id) {
      void run(
        id,
        endpoints(),
        (url) => api.rotateKey(url, id),
        (r) => {
          am().configs[id] = r.configs;
          am().node[id] = 0;
          am().confirm = null;
          am().open = id;
          merge(id, r.device);
        },
      );
    },
    remove(id) {
      void run(
        id,
        urlFor(id),
        (url) => api.revokeDevice(url, id),
        () => {
          if (data.amnezia) data.amnezia.devices = data.amnezia.devices.filter((x) => x.id !== id);
          data.wireguard = data.wireguard.filter((x) => x.id !== id);
          data.devices = data.devices.filter((x) => x.id !== id);
          data.user.devices_used = Math.max(0, data.user.devices_used - 1);
          delete am().configs[id];
          am().confirm = null;
          if (am().open === id) am().open = null;
        },
      );
    },
    menu(id) {
      const was = am().menu;
      am().menu = id;
      render();
      if (!id && was) focus?.(back(was));
    },
    renameStart(id) {
      const value = (find(id) ?? wg(id))?.label ?? linkDevice(id)?.model;
      if (value === undefined) return;
      am().menu = null;
      am().confirm = null;
      am().error = "";
      am().errorAt = "";
      am().rename = { id, value };
      render();
    },
    renameInput(value) {
      const r = am().rename;
      if (r) r.value = value; // no draw: it would drop the cursor
    },
    renameCancel: cancelRename,
    renameSave() {
      const r = am().rename;
      if (!r) return;
      const value = r.value.trim();
      const x = find(r.id);
      const w = wg(r.id);
      const ld = linkDevice(r.id);
      if (!value || (!x && !w && !ld) || value === (x ?? w ? (x ?? w)!.label : ld!.model)) return cancelRename();
      void run(
        `rename:${r.id}`,
        urlFor(r.id),
        (url) => api.renameDevice(url, r.id, value),
        (ans) => {
          if (w) w.label = ans.device?.label || value;
          else if (ld) ld.model = ans.device?.label || value; // the name as the server cleaned it
          else if (ans.device) merge(r.id, { ...ans.device, stale: x!.stale, stale_reason: x!.stale_reason, min_clients: x!.min_clients.length ? x!.min_clients : ans.device.min_clients });
          else x!.label = value;
          am().rename = null;
        },
      ).then((ok) => ok && focus?.(back(r.id)));
    },
  };
}
