import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import App from "./App";
import ErrorBoundary from "./ErrorBoundary";
import "./styles.css";
import { bootstrapTheme } from "./theme";

const reportRendererFailure = (value: unknown) => {
  const error = value instanceof Error ? value : new Error(String(value));
  window.relayPrint?.reportRendererError({ message: error.message, stack: error.stack });
};

window.addEventListener("error", (event) => reportRendererFailure(event.error ?? event.message));
window.addEventListener("unhandledrejection", (event) => reportRendererFailure(event.reason));

try {
  bootstrapTheme();
} catch (error) {
  reportRendererFailure(error);
}

const root = document.getElementById("root");
if (!root) throw new Error("RelayPrint renderer root is unavailable");
createRoot(root).render(
  <StrictMode>
    <ErrorBoundary><App /></ErrorBoundary>
  </StrictMode>,
);
