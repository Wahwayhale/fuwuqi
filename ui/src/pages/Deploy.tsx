import { useState, useCallback } from 'react';
import { api, type ScanResult } from '../api/client';

type Step = 'upload' | 'confirm' | 'deploying' | 'done';

export function DeployPage() {
  const [step, setStep] = useState<Step>('upload');
  const [scanResult, setScanResult] = useState<ScanResult | null>(null);
  const [serviceName, setServiceName] = useState('');
  const [memoryMB, setMemoryMB] = useState(512);
  const [diskGB, setDiskGB] = useState(5);
  const [port, setPort] = useState(3000);
  const [error, setError] = useState('');
  const [serviceId, setServiceId] = useState('');
  const [dragOver, setDragOver] = useState(false);

  const handleFile = useCallback(async (file: File) => {
    setError('');
    try {
      const result = await api.projects.upload(file);
      setScanResult(result);
      setPort(result.port);
      setServiceName(file.name.replace(/\.(zip|tar\.gz|gz)$/, ''));
      setStep('confirm');
    } catch (err: any) {
      setError(err.message);
    }
  }, []);

  const handleDrop = useCallback((e: React.DragEvent) => {
    e.preventDefault();
    setDragOver(false);
    const file = e.dataTransfer.files[0];
    if (file) handleFile(file);
  }, [handleFile]);

  const handleDeploy = async () => {
    if (!scanResult) return;
    setStep('deploying');
    setError('');
    try {
      const result = await api.services.create({
        name: serviceName,
        project_source: 'upload',
        project_type: scanResult.type,
        runtime_version: scanResult.version,
        port,
        memory_limit_mb: memoryMB,
        disk_limit_gb: diskGB,
      });
      setServiceId(result.id);
      setStep('done');
    } catch (err: any) {
      setError(err.message);
      setStep('confirm');
    }
  };

  const typeLabels: Record<string, string> = {
    nodejs: 'Node.js',
    python: 'Python',
    java: 'Java',
    go: 'Go',
    docker: 'Docker',
    static: '静态网站',
    unknown: '未知',
  };

  return (
    <div className="p-6 max-w-2xl mx-auto">
      <h2 className="text-2xl font-bold text-white mb-6">部署新服务</h2>

      {step === 'upload' && (
        <div
          onDrop={handleDrop}
          onDragOver={(e) => { e.preventDefault(); setDragOver(true); }}
          onDragLeave={() => setDragOver(false)}
          className={`border-2 border-dashed rounded-xl p-12 text-center transition-colors ${
            dragOver ? 'border-blue-500 bg-blue-500/10' : 'border-slate-700 bg-slate-900'
          }`}
        >
          <div className="text-4xl mb-4">📁</div>
          <p className="text-lg text-slate-300 mb-2">拖拽项目文件到此处</p>
          <p className="text-sm text-slate-500 mb-4">支持 .zip 和 .tar.gz 格式</p>
          <label className="px-4 py-2 bg-blue-600 hover:bg-blue-700 text-white rounded-lg text-sm font-medium cursor-pointer transition-colors">
            选择文件
            <input
              type="file"
              accept=".zip,.tar.gz,.gz"
              className="hidden"
              onChange={(e) => {
                const file = e.target.files?.[0];
                if (file) handleFile(file);
              }}
            />
          </label>
          {error && <p className="text-red-400 text-sm mt-4">{error}</p>}
        </div>
      )}

      {step === 'confirm' && scanResult && (
        <div className="space-y-6">
          <div className="bg-slate-900 rounded-xl border border-slate-800 p-4">
            <h3 className="text-sm text-slate-400 mb-2">项目识别结果</h3>
            <div className="flex items-center gap-4">
              <span className="px-3 py-1 bg-blue-600/20 text-blue-400 rounded-full text-sm font-medium">
                {typeLabels[scanResult.type] || scanResult.type}
              </span>
              <span className="text-sm text-slate-500">版本 {scanResult.version}</span>
              <span className="text-sm text-slate-500">端口 {scanResult.port}</span>
              <span className="text-sm text-slate-500">置信度 {(scanResult.confidence * 100).toFixed(0)}%</span>
            </div>
          </div>

          <div className="space-y-4">
            <div>
              <label className="block text-sm text-slate-400 mb-1">服务名称</label>
              <input
                type="text"
                value={serviceName}
                onChange={(e) => setServiceName(e.target.value)}
                className="w-full px-3 py-2 bg-slate-800 border border-slate-700 rounded-lg text-white focus:outline-none focus:border-blue-500"
              />
            </div>
            <div className="grid grid-cols-3 gap-4">
              <div>
                <label className="block text-sm text-slate-400 mb-1">内存 (MB)</label>
                <input
                  type="number"
                  value={memoryMB}
                  onChange={(e) => setMemoryMB(Number(e.target.value))}
                  className="w-full px-3 py-2 bg-slate-800 border border-slate-700 rounded-lg text-white focus:outline-none focus:border-blue-500"
                />
              </div>
              <div>
                <label className="block text-sm text-slate-400 mb-1">磁盘 (GB)</label>
                <input
                  type="number"
                  value={diskGB}
                  onChange={(e) => setDiskGB(Number(e.target.value))}
                  className="w-full px-3 py-2 bg-slate-800 border border-slate-700 rounded-lg text-white focus:outline-none focus:border-blue-500"
                />
              </div>
              <div>
                <label className="block text-sm text-slate-400 mb-1">端口</label>
                <input
                  type="number"
                  value={port}
                  onChange={(e) => setPort(Number(e.target.value))}
                  className="w-full px-3 py-2 bg-slate-800 border border-slate-700 rounded-lg text-white focus:outline-none focus:border-blue-500"
                />
              </div>
            </div>
          </div>

          {error && <p className="text-red-400 text-sm">{error}</p>}

          <div className="flex gap-3">
            <button
              onClick={() => setStep('upload')}
              className="px-4 py-2 bg-slate-700 hover:bg-slate-600 text-white rounded-lg text-sm transition-colors"
            >
              返回
            </button>
            <button
              onClick={handleDeploy}
              className="px-6 py-2 bg-blue-600 hover:bg-blue-700 text-white rounded-lg text-sm font-medium transition-colors"
            >
              开始部署
            </button>
          </div>
        </div>
      )}

      {step === 'deploying' && (
        <div className="text-center py-12">
          <div className="inline-block w-12 h-12 border-4 border-blue-500 border-t-transparent rounded-full animate-spin mb-4" />
          <p className="text-lg text-white">正在部署...</p>
          <p className="text-sm text-slate-500 mt-2">构建镜像并启动容器，请稍候</p>
        </div>
      )}

      {step === 'done' && (
        <div className="text-center py-12">
          <div className="text-5xl mb-4">✅</div>
          <p className="text-lg text-white mb-2">部署成功！</p>
          <p className="text-sm text-slate-500 mb-6">服务 <strong className="text-white">{serviceName}</strong> 已创建</p>
          <div className="flex gap-3 justify-center">
            <a
              href={`/service/${serviceId}`}
              className="px-4 py-2 bg-blue-600 hover:bg-blue-700 text-white rounded-lg text-sm transition-colors"
            >
              查看详情
            </a>
            <a
              href="/deploy"
              onClick={() => { setStep('upload'); setScanResult(null); }}
              className="px-4 py-2 bg-slate-700 hover:bg-slate-600 text-white rounded-lg text-sm transition-colors"
            >
              继续部署
            </a>
          </div>
        </div>
      )}
    </div>
  );
}