'use client';

import React, { Component, ReactNode } from 'react';
import { AlertTriangle, RefreshCw } from 'lucide-react';
import { Icon } from '@/yads/components/Icon';
import { Button } from '@/yads/components/Button';
import { isPartFailure } from '@/utils/lazy-part';

interface Props {
  children: ReactNode;
  fallback?: ReactNode;
}

interface State {
  hasError: boolean;
  error: Error | null;
  errorInfo: React.ErrorInfo | null;
}

/**
 * Error Boundary Component
 * Catches component errors and displays fallback UI
 * Prevents white screen of death
 */
export class ErrorBoundary extends Component<Props, State> {
  constructor(props: Props) {
    super(props);
    this.state = {
      hasError: false,
      error: null,
      errorInfo: null,
    };
  }

  static getDerivedStateFromError(error: Error): Partial<State> {
    return {
      hasError: true,
      error,
    };
  }

  componentDidCatch(error: Error, errorInfo: React.ErrorInfo) {
    console.error('ErrorBoundary caught an error:', error, errorInfo);
    this.setState({
      error,
      errorInfo,
    });
  }

  handleReset = () => {
    // React keeps a failed download for good, so showing it again would fail
    // again; a new page downloads it. Offline there is no page to reload to.
    if (isPartFailure(this.state.error)) {
      if (navigator.onLine !== false) window.location.reload();
      return;
    }
    this.setState({
      hasError: false,
      error: null,
      errorInfo: null,
    });
  };

  render() {
    if (this.state.hasError) {
      if (this.props.fallback) {
        return this.props.fallback;
      }

      return (
        <div className="min-h-screen flex items-center justify-center bg-surface-canvas p-4">
          <div className="max-w-md w-full bg-surface-background-primary rounded-container-outer p-4 border border-content-danger/30">
            <div className="flex items-center gap-3 mb-4">
              <Icon icon={AlertTriangle} size="x-large" className="text-content-danger" />
              <h2 className="text-xl font-semibold text-content-primary">
                Something went wrong
              </h2>
            </div>

            <p className="text-content-subtle mb-4">
              {isPartFailure(this.state.error)
                ? 'A part of this page could not be downloaded. Check your connection, then try again.'
                : 'An error occurred while rendering this component. This has been logged to the console.'}
            </p>

            {import.meta.env.DEV && this.state.error && (
              <details className="mb-4">
                <summary className="cursor-pointer text-sm text-content-subtle mb-2">
                  Error details (development only)
                </summary>
                <pre className="text-xs bg-surface-background-subtle p-3 rounded overflow-auto max-h-40">
                  {this.state.error.toString()}
                  {this.state.errorInfo?.componentStack}
                </pre>
              </details>
            )}

            <div className="flex gap-3">
              <Button
                onClick={this.handleReset}
                appearance="primary"
                className="flex items-center gap-2"
              >
                <Icon icon={RefreshCw} />
                Try again
              </Button>
              <Button
                onClick={() => window.location.reload()}
                appearance="secondary"
              >
                Reload page
              </Button>
            </div>
          </div>
        </div>
      );
    }

    return this.props.children;
  }
}

