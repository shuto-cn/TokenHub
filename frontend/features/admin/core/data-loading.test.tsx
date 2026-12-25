import { describe, expect, it } from "vitest";
import { loadPlanForView } from "./data-loading";
import type { AdminUser, ViewKey } from "./types";

function adminUser(role: string): AdminUser {
  return {
    id: `usr_${role}`,
    username: role,
    name: role,
    email: `${role}@example.test`,
    role,
    team_id: "team_ui",
    status: "active",
  };
}

const pluginFlags = [
  "plugins",
  "pluginMarketplace",
  "pluginChain",
  "pluginUI",
  "pluginActions",
  "pluginBackgroundJobs",
] as const;

function pluginLoads(role: string, view: ViewKey) {
  const plan = loadPlanForView(adminUser(role), view);
  return pluginFlags.filter((flag) => plan[flag]);
}

describe("loadPlanForView plugin requests", () => {
  it("skips admin-only plugin endpoints for ordinary users on the overview", () => {
    const plan = loadPlanForView(adminUser("user"), "overview");

    expect(pluginLoads("user", "overview")).toEqual([]);
    expect(plan.overview).toBe(true);
    expect(plan.breakdown).toBe(true);
    expect(plan.timeseries).toBe(true);
    expect(plan.resources).toContain("announcements");
  });

  it("skips admin-only plugin endpoints for team leaders on the overview", () => {
    const plan = loadPlanForView(adminUser("team_leader"), "overview");

    expect(pluginLoads("team_leader", "overview")).toEqual([]);
    expect(plan.users).toBe(true);
    expect(plan.resources).toEqual(expect.arrayContaining(["teams", "announcements"]));
  });

  it("keeps team-scoped usage resources without requesting plugin contributions", () => {
    const plan = loadPlanForView(adminUser("team_leader"), "usage");

    expect(pluginLoads("team_leader", "usage")).toEqual([]);
    expect(plan.resources).toEqual(expect.arrayContaining(["teams", "cost-centers"]));
  });

  it("still loads plugin contributions for administrators", () => {
    expect(pluginLoads("admin", "overview")).toEqual([...pluginFlags]);
    expect(pluginLoads("admin", "usage")).toEqual(["pluginUI", "pluginActions", "pluginBackgroundJobs"]);
    expect(pluginLoads("admin", "plugins")).toEqual([...pluginFlags]);
  });
});
