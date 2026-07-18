import { Component, type ErrorInfo, type ReactNode } from "react";
import { FolderOpen, RotateCcw, Settings2, TriangleAlert } from "lucide-react";
import { themeStorageKey } from "./theme";

type Props = { children: ReactNode };
type State = { error: Error | null; logError: string };

export default class ErrorBoundary extends Component<Props, State> {
  state: State = { error: null, logError: "" };

  static getDerivedStateFromError(error: Error): State {
    return { error, logError: "" };
  }

  componentDidCatch(error: Error, info: ErrorInfo): void {
    window.relayPrint?.reportRendererError({
      message: error.message,
      stack: error.stack,
      componentStack: info.componentStack ?? undefined,
    });
  }

  private resetDisplaySettings = (): void => {
    try {
      window.localStorage.removeItem(themeStorageKey);
      window.localStorage.removeItem("relayprint-ui-scale");
    } finally {
      window.location.reload();
    }
  };

  private openLogs = async (): Promise<void> => {
    try {
      if (!window.relayPrint) throw new Error("Log folder is available in the installed desktop app");
      await window.relayPrint.openLogs();
      this.setState({ logError: "" });
    } catch (error) {
      this.setState({ logError: error instanceof Error ? error.message : "Could not open the log folder" });
    }
  };

  render(): ReactNode {
    if (!this.state.error) return this.props.children;
    return (
      <main className="fatal-state" role="alert">
        <TriangleAlert size={28} />
        <h1>RelayPrint needs to reload</h1>
        <p>The background service is still running. Reload the window to continue.</p>
        <div className="fatal-actions"><button className="primary-button" onClick={() => window.location.reload()}><RotateCcw size={15} /> Reload window</button><button className="secondary-button" onClick={this.resetDisplaySettings}><Settings2 size={15} /> Reset display settings</button><button className="secondary-button" disabled={!window.relayPrint} onClick={() => void this.openLogs()}><FolderOpen size={15} /> Open logs</button></div>
        {this.state.logError ? <small className="diagnostics-error">{this.state.logError}</small> : null}
      </main>
    );
  }
}
