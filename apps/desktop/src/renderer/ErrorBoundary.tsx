import { Component, type ErrorInfo, type ReactNode } from "react";
import { RotateCcw, TriangleAlert } from "lucide-react";

type Props = { children: ReactNode };
type State = { error: Error | null };

export default class ErrorBoundary extends Component<Props, State> {
  state: State = { error: null };

  static getDerivedStateFromError(error: Error): State {
    return { error };
  }

  componentDidCatch(error: Error, info: ErrorInfo): void {
    window.relayPrint?.reportRendererError({
      message: error.message,
      stack: error.stack,
      componentStack: info.componentStack ?? undefined,
    });
  }

  render(): ReactNode {
    if (!this.state.error) return this.props.children;
    return (
      <main className="fatal-state" role="alert">
        <TriangleAlert size={28} />
        <h1>RelayPrint needs to reload</h1>
        <p>The background service is still running. Reload the window to continue.</p>
        <button className="primary-button" onClick={() => window.location.reload()}><RotateCcw size={15} /> Reload window</button>
      </main>
    );
  }
}
