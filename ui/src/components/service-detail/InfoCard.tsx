export function InfoCard({ label, value }: { label: string; value: string }) {
  return (
    <div className="rounded-xl border border-slate-800 bg-slate-900 p-3 sm:p-4">
      <p className="text-sm text-slate-400">{label}</p>
      <p className="break-words text-base font-medium text-white sm:text-lg">{value}</p>
    </div>
  );
}
