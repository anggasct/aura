import { Component, type ErrorInfo, type ReactNode } from 'react';
import { reportClientError, scrubTelemetryText } from '../platform/telemetry';
import { AlertTriangleIcon, RefreshIcon } from './Icons';

interface ErrorBoundaryProps {
  children: ReactNode;
}

interface ErrorBoundaryState {
  hasError: boolean;
  errorTitle: string;
  errorDetail: string;
  showDetails: boolean;
}

export class ErrorBoundary extends Component<ErrorBoundaryProps, ErrorBoundaryState> {
  state: ErrorBoundaryState = {
    hasError: false,
    errorTitle: '',
    errorDetail: '',
    showDetails: false,
  };

  static getDerivedStateFromError(error: Error): Partial<ErrorBoundaryState> {
    return {
      hasError: true,
      errorTitle: scrubTelemetryText(error.message || 'Unexpected rendering error', 200),
      errorDetail: scrubTelemetryText(error.stack || error.message || '', 2048),
    };
  }

  componentDidCatch(error: Error, info: ErrorInfo): void {
    const componentLine = (info.componentStack || '')
      .split('\n')
      .map((line) => line.trim())
      .find((line) => line.length > 0);
    void reportClientError({
      kind: 'render_crash',
      severity: 'fatal',
      title: `${error.name || 'RenderError'}: ${error.message || 'Component render failed'}`,
      message: error.message || 'React ErrorBoundary caught a fatal render error',
      component: componentLine || 'ErrorBoundary',
      stack_trace: [error.stack || '', info.componentStack || ''].filter(Boolean).join('\n'),
    });
  }

  handleReload = (): void => {
    if (typeof window !== 'undefined') {
      window.location.reload();
    }
  };

  handleReset = (): void => {
    this.setState({ hasError: false, errorTitle: '', errorDetail: '', showDetails: false });
  };

  render(): ReactNode {
    if (!this.state.hasError) {
      return this.props.children;
    }

    return (
      <div className="wizard-shell" data-testid="error-boundary-fallback">
        <div className="card wizard-card" role="alert">
          <div className="row-actions" style={{ color: 'var(--danger-ink)' }}>
            <AlertTriangleIcon size={20} />
            <h1 className="card-title">Workspace Encountered an Unexpected Error</h1>
          </div>
          <p className="card-subtitle">
            A scrubbed crash report has been queued for Station Health &amp; Diagnostics. Your session state on
            Station is unaffected.
          </p>
          <div className="banner banner-danger">
            <span className="mono" style={{ fontSize: 12.5 }}>
              {this.state.errorTitle || 'Render failure'}
            </span>
          </div>
          <div className="row-actions" style={{ justifyContent: 'space-between', flexWrap: 'wrap' }}>
            <button
              type="button"
              className="btn btn-sm"
              onClick={() => this.setState((s) => ({ showDetails: !s.showDetails }))}
            >
              {this.state.showDetails ? 'Hide Technical Summary' : 'Technical Summary'}
            </button>
            <div className="row-actions">
              <button type="button" className="btn btn-sm" onClick={this.handleReset}>
                Try Recovering
              </button>
              <button type="button" className="btn btn-primary btn-sm" onClick={this.handleReload}>
                <RefreshIcon size={14} />
                <span>Reload Workspace</span>
              </button>
            </div>
          </div>
          {this.state.showDetails && this.state.errorDetail && (
            <pre
              className="mono"
              style={{
                margin: 0,
                padding: 12,
                borderRadius: 'var(--radius-sm)',
                background: 'var(--bg-subtle)',
                fontSize: 11.5,
                overflowX: 'auto',
                maxHeight: 220,
              }}
            >
              {this.state.errorDetail}
            </pre>
          )}
        </div>
      </div>
    );
  }
}
