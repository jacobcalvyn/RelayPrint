export type AgentRequest = {
  path: string;
  method?: "GET" | "POST";
  body?: unknown;
};

const allowedRoutes: Array<{ method: string; pattern: RegExp }> = [
  { method: "GET", pattern: /^\/v1\/state$/ },
  { method: "POST", pattern: /^\/v1\/printers\/refresh$/ },
  { method: "POST", pattern: /^\/v1\/printers\/[a-zA-Z0-9_-]+\/(share|install|remove)$/ },
  { method: "POST", pattern: /^\/v1\/system\/printers\/open-settings$/ },
  { method: "POST", pattern: /^\/v1\/system\/network\/open-settings$/ },
  { method: "POST", pattern: /^\/v1\/network\/(check|discover)$/ },
  { method: "POST", pattern: /^\/v1\/devices\/probe$/ },
  { method: "POST", pattern: /^\/v1\/devices\/[a-zA-Z0-9_-]+\/access$/ },
  { method: "POST", pattern: /^\/v1\/devices\/[a-zA-Z0-9_-]+\/pair$/ },
  { method: "POST", pattern: /^\/v1\/devices\/[a-zA-Z0-9_-]+\/forget$/ },
  { method: "POST", pattern: /^\/v1\/jobs$/ },
  { method: "POST", pattern: /^\/v1\/jobs\/[a-zA-Z0-9_-]+\/cancel$/ },
  { method: "POST", pattern: /^\/v1\/printers\/[a-zA-Z0-9_-]+\/jobs\/[a-zA-Z0-9_-]+\/cancel$/ },
  { method: "POST", pattern: /^\/v1\/settings\/owner$/ },
  { method: "POST", pattern: /^\/v1\/pairing\/rotate$/ },
];

export function isAllowedAgentRequest(input: AgentRequest): boolean {
  const method = input.method ?? "GET";
  return allowedRoutes.some((route) => route.method === method && route.pattern.test(input.path));
}
