// The live data a render test sets before rendering.
export const live = { spaces: [], panes: [], terminals: [], agents: [], machines: [], shared: {}, checking: true, visible: true, calls: [] };
export const spaces = () => live.spaces, panes = () => live.panes, terminals = () => live.terminals;
export const agents = () => live.agents, machines = () => live.machines, shared = key => live.shared[key];
export const checking = () => live.checking;
export const setBadge = () => null, closeOverlay = () => null, run = () => null, props = () => ({});
export const exec = async () => ({ code: 1 }), hc = async args => { live.calls.push(args); return { code: 1 }; }, home = () => "/home", appHome = () => "/home/.config/herdr-app";
export const readTextFile = async () => null, knownAgents = async () => [], openOverlay = () => "", settings = () => ({ zoom: 1, font_family: "Mono" }), window = () => ({ visible: live.visible });
export const nextCommand = () => new Promise(() => {});
