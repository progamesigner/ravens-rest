// The live data a render test sets before rendering.
export const live = { spaces: [], panes: [], terminals: [], agents: [], machines: [], shared: {} };
export const spaces = () => live.spaces, panes = () => live.panes, terminals = () => live.terminals;
export const agents = () => live.agents, machines = () => live.machines, shared = key => live.shared[key];
export const checking = () => true;
export const setBadge = () => null, closeOverlay = () => null, run = () => null, props = () => ({});
export const exec = async () => ({ code: 1 }), hc = async () => ({ code: 1 }), home = () => "/home", readTextFile = async () => null;
export const nextCommand = () => new Promise(() => {});
