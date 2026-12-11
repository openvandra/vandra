export function WatchOutput({ output }: { output: string }) {
  return (
    <pre className="max-h-60 overflow-auto whitespace-pre-wrap wrap-break-word font-mono text-xs">
      {output}
    </pre>
  );
}
