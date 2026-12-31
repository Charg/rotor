// Board documents for the tests, shaped as "rotor board --json" prints them.

export const FOLDER = "/code/demo";

export function job(id, more = {}) {
  return {
    id, slug: "job", title: `job-${id} - Title of ${id}`, status: "x", kind: "", pr: "", path: `/data/jobs/job-${id}/spec.md`, repo: "demo",
    tickets: [], callout: null, state: null, held: null, pr_status: null, worker_terminal: null, actions: [], ...more,
  };
}

const TITLES = { "needs-you": "Needs you", running: "Running", queued: "Queued", drafts: "Drafts", done: "Done" };

// board is a document with the jobs given by section; a number is a count without jobs.
export function board(jobs = {}, more = {}) {
  return {
    schema: 1, version: "1.2.3", project: "demo", data: "/data", at: "2026-01-02T03:04:05Z", core: "up",
    reconciler: { checked_at: "2026-01-02T03:04:00Z", stale: false }, paused: null, limited: null, open_concerns: 0, problems: [],
    sections: Object.entries(TITLES).map(([id, title]) => {
      const list = jobs[id] ?? [];
      return typeof list === "number" ? { id, title, count: list, jobs: [] } : { id, title, count: list.length, jobs: list };
    }),
    ...more,
  };
}

export const printed = (doc) => ({ code: 0, stdout: JSON.stringify(doc), stderr: "" });
export const refused = (stderr) => ({ code: 1, stdout: "", stderr: `rotor: ${stderr}\n` });

// here is a space in the demo project with a terminal and the mod in its tabs.
export const here = () => ({
  spaces: [{ id: "s1", active: true, machine: null, folder: FOLDER, tabs: [{ id: "a", active: false }, { id: "b", active: true }] }],
  panes: [{ pane: "p1", tab: "a", terminal: "t1", cwd: FOLDER }, { pane: "p2", tab: "b", terminal: null, mod: "rotor" }],
});

// deferred is a promise a test settles.
export function deferred() {
  const out = {};
  out.promise = new Promise((resolve, reject) => Object.assign(out, { resolve, reject }));
  return out;
}
