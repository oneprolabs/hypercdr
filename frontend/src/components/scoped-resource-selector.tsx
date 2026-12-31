import React, { useEffect, useRef, useState } from 'react';
import { Check, Layers3, LoaderCircle, Minus, AlertTriangle, Trash2 } from 'lucide-react';

export type ScopedResourceOption = {
  key: string;
  label: string;
  kind?: string;
  detail?: string;
  count?: number;
  defaultSelected?: boolean;
  names?: string[];
  objectLabels?: Record<string, Record<string, string>> | null;
  dependencies?: Record<string, Array<{ kind: string; name: string }>>;
};

export type ScopedResourceSelection = {
  mode: 'all' | 'custom' | 'exclude';
  namespaceScoped: string[];
  clusterScoped: string[];
  includeRules?: ResourceFilterRule[];
  excludeRules?: ResourceFilterRule[];
};

export type ResourceFilterRule = {
  mode: 'label' | 'object';
  resource?: string;
  names?: string[];
  label?: string;
  dependency?: boolean;
  dependencies?: Array<{ kind: string; name: string; selected?: boolean }>;
};

type Props = {
  value: ScopedResourceSelection;
  onChange: (value: ScopedResourceSelection) => void;
  namespaceResources: ScopedResourceOption[];
  purpose: 'backup' | 'restore';
  detailedRestore?: boolean;
  compact?: boolean;
  customResourcesLoaded?: boolean;
  onRequestCustomResources?: () => Promise<boolean>;
  disabled?: boolean;
  drafts?: React.RefObject<ScopedResourceDrafts>;
  customUnavailableReason?: string;
};

export type ScopedResourceDrafts = {
  custom?: ScopedResourceSelection;
  exclude?: ScopedResourceSelection;
  lastMode?: 'custom' | 'exclude';
};

export const resourceSelectionValid = (value: ScopedResourceSelection) => {
  if (value.mode === 'all') return true;
  const hasRule = [...(value.includeRules || []), ...(value.excludeRules || [])].some(rule =>
    rule.mode === 'label' ? Boolean(rule.label?.trim()) : Boolean(rule.resource && rule.names?.length)
  );
  return hasRule;
};

const toggle = (items: string[], key: string) => items.includes(key) ? items.filter(item => item !== key) : [...items, key].sort();

// Restore retains its existing exclusion-only interaction and generic Restore
// parameter mapping. The include/exclude editor below is for protection scope.
export function ScopedResourceSelector(props: Props) {
  return props.purpose === 'restore' ? <RestoreResourceSelector {...props} /> : <ProtectionResourceSelector {...props} />;
}

function ProtectionResourceSelector({ value, onChange, namespaceResources, compact = false, customResourcesLoaded = true, onRequestCustomResources, disabled = false, drafts, customUnavailableReason }: Props) {
  const localDrafts = useRef<ScopedResourceDrafts>({});
  const cache = drafts || localDrafts;
  const mounted = useRef(true);
  const [loading, setLoading] = useState(false);
  const [loadError, setLoadError] = useState('');
  useEffect(() => { mounted.current = true; return () => { mounted.current = false; }; }, []);
  const custom = value.mode !== 'all';
  const remember = () => {
    if (value.mode !== 'all') {
      cache.current[value.mode] = { ...value, namespaceScoped: [...value.namespaceScoped], clusterScoped: [...value.clusterScoped] };
      cache.current.lastMode = value.mode;
    }
  };
  const changeMode = (mode: 'all' | 'custom' | 'exclude') => {
    remember();
    onChange(mode === 'all' ? { mode, namespaceScoped: [], clusterScoped: [] } : cache.current[mode] || { mode, namespaceScoped: [], clusterScoped: [] });
  };
  const selectCustom = async () => {
    if (custom || loading || disabled || customUnavailableReason) return;
    setLoadError('');
    if (!customResourcesLoaded && onRequestCustomResources) {
      setLoading(true);
      try {
        if (!await onRequestCustomResources()) {
          if (mounted.current) setLoadError('Resource discovery did not complete. Try Custom again.');
          return;
        }
      } catch {
        if (mounted.current) setLoadError('Resource discovery failed. Try Custom again.');
        return;
      } finally {
        if (mounted.current) setLoading(false);
      }
    }
    if (mounted.current) changeMode(cache.current.lastMode || 'exclude');
  };
  const resources = namespaceResources;
  const includeRules = value.includeRules || [];
  const excludeRules = value.excludeRules || [];
  const [labelDrafts, setLabelDrafts] = useState<Record<string, string>>({});
  const [invalidLabels, setInvalidLabels] = useState<Record<string, boolean>>({});
  const labelPattern = /^(?:[A-Za-z0-9](?:[A-Za-z0-9.-]*[A-Za-z0-9])?\/)?[A-Za-z0-9](?:[A-Za-z0-9_.-]*[A-Za-z0-9_])?=[A-Za-z0-9](?:[A-Za-z0-9_.-]*[A-Za-z0-9])?$/;
  useEffect(() => {
    const closePickers = (event: MouseEvent) => {
      const target = event.target as HTMLElement;
      document.querySelectorAll<HTMLDetailsElement>('.hbdr-resource-object-picker[open], .hbdr-resource-filter-dependencies-picker[open], .hbdr-resource-label-overflow[open]').forEach(picker => {
        if (!picker.contains(target)) picker.open = false;
      });
    };
    document.addEventListener('click', closePickers);
    return () => document.removeEventListener('click', closePickers);
  }, []);
  const updateRules = (kind: 'includeRules' | 'excludeRules', rules: ResourceFilterRule[]) => onChange({ ...value, [kind]: rules });
  const addRule = (kind: 'includeRules' | 'excludeRules', mode: 'label' | 'object') => updateRules(kind, [...(kind === 'includeRules' ? includeRules : excludeRules), mode === 'label' ? { mode, label: '' } : { mode, resource: resources[0]?.kind || resources[0]?.label || '', names: [] }]);
  const removeRule = (kind: 'includeRules' | 'excludeRules', index: number) => updateRules(kind, (kind === 'includeRules' ? includeRules : excludeRules).filter((_, itemIndex) => itemIndex !== index));
  const editRule = (kind: 'includeRules' | 'excludeRules', index: number, patch: Partial<ResourceFilterRule>) => {
    const current = kind === 'includeRules' ? includeRules : excludeRules;
    let nextPatch = patch;
    if (kind === 'includeRules' && current[index]?.mode === 'object' && patch.names) {
      const rule = current[index];
      const option = resources.find(item => (item.kind || item.label) === (patch.resource ?? rule.resource));
      const dependencyKey = (item: { kind: string; name: string }) => `${item.kind}/${item.name}`;
      const previous = new Map(rule.dependencies?.map(item => [dependencyKey(item), item.selected]));
      const dependencies = new Map<string, NonNullable<ResourceFilterRule['dependencies']>[number]>();
      for (const name of patch.names) {
        for (const item of option?.dependencies?.[name] || []) {
          const key = dependencyKey(item);
          dependencies.set(key, { ...item, selected: previous.get(key) ?? true });
        }
      }
      nextPatch = { ...patch, dependencies: [...dependencies.values()] };
    }
    const updated = current.map((rule, itemIndex) => itemIndex === index ? { ...rule, ...nextPatch } : rule);
    updateRules(kind, updated);
  };
  const emptyMatchingObjects = (message: string) => <div className="hbdr-resource-filter-dependencies-picker hbdr-resource-matches-empty" role="status">
    <span>{message}</span><b aria-hidden="true">▾</b>
  </div>;
  const renderMatchingObjects = (label: string) => {
    const pairs = label.split(';').map(item => item.trim()).filter(Boolean).map(item => {
      const separator = item.indexOf('=');
      return [item.slice(0, separator), item.slice(separator + 1)];
    });
    if (!pairs.length) return emptyMatchingObjects('No label entered');
    const hasLabelCatalog = resources.some(resource => resource.objectLabels != null);
    if (!hasLabelCatalog) return emptyMatchingObjects(customResourcesLoaded ? 'Label catalog unavailable' : 'Loading objects…');
    const matches = resources.flatMap(resource => Object.entries(resource.objectLabels || {})
      .filter(([, labels]) => pairs.every(([key, value]) => labels[key] === value))
      .map(([name]) => `${resource.kind || resource.label}/${name}`)).sort();
    const objects = [...new Set(matches)];
    if (!objects.length) return emptyMatchingObjects('No matching objects');
    return <details className="hbdr-resource-filter-dependencies-picker">
      <summary aria-label={`Matching objects (${objects.length})`}>
        <span className="hbdr-resource-filter-dependencies">
          {objects.slice(0, 2).map(object => <em key={object} title={object}>{object}</em>)}
          {objects.length > 2 && <i>+{objects.length - 2} more</i>}
        </span><b>▾</b>
      </summary>
      <ul className="hbdr-resource-filter-dependencies-menu hbdr-resource-matches-list">
        {objects.map(object => <li key={object}>{object}</li>)}
      </ul>
    </details>;
  };
  const renderRules = (kind: 'includeRules' | 'excludeRules', title: string, description: string) => {
    const rules = kind === 'includeRules' ? includeRules : excludeRules;
    const hasLabelRules = rules.some(rule => rule.mode === 'label');
    const hasDependencyRules = kind === 'includeRules' && rules.some(rule => rule.mode === 'object');
    const resultHeading = hasLabelRules ? (hasDependencyRules ? 'Matches / Dependencies' : 'Matching Objects') : 'Dependencies';
    return <section className={`hbdr-resource-filter-rules ${kind === 'excludeRules' ? 'is-exclude' : ''}`} aria-label={title}>
      <div className="hbdr-resource-filter-rules-head"><div><strong>{title}</strong><span>{description}</span></div><div><button type="button" onClick={() => addRule(kind, 'label')}>＋ Label rule</button><button type="button" onClick={() => addRule(kind, 'object')}>＋ Object rule</button></div></div>
      {rules.length > 0 && <div className="hbdr-resource-filter-table-head"><span>Filter</span><span>Selection</span><span>Objects / labels</span><span>{resultHeading}</span><span>Actions</span></div>}
      {rules.length === 0 && <p className="hbdr-resource-scope-hint">No rules added.</p>}
      {rules.map((rule, index) => {
        const ruleKey = `${kind}-${index}`;
        const labels = (rule.label || '').split(';').map(item => item.trim()).filter(Boolean);
        return <div key={ruleKey} className={`hbdr-resource-filter-rule${rule.dependency ? ' is-dependency' : ''}`}>
        <span className="hbdr-resource-filter-rule-mode">{rule.dependency ? 'Dependency' : rule.mode === 'label' ? 'Label' : 'Objects'}</span>
        {rule.mode === 'label' ? <div className="hbdr-resource-label-editor">
          <div className="hbdr-resource-label-chips">
            {labels.slice(0, 2).map((label, labelIndex) => <React.Fragment key={label}>
              {labelIndex > 0 && <b>AND</b>}
              <em title={label}>{label}<button type="button" onClick={() => editRule(kind, index, { label: labels.filter(item => item !== label).join('; ') })} aria-label={`Remove ${label}`}>×</button></em>
            </React.Fragment>)}

          </div>
          <input className={invalidLabels[ruleKey] ? 'is-invalid' : ''} value={labelDrafts[ruleKey] || ''} placeholder="Add label, e.g. app=mysql · press Enter"
            onChange={event => {
              const draft = event.target.value;
              setLabelDrafts(previous => ({ ...previous, [ruleKey]: draft }));
              setInvalidLabels(previous => ({ ...previous, [ruleKey]: Boolean(draft.trim()) && !labelPattern.test(draft.trim()) }));
            }}
            onKeyDown={event => {
              if (event.key !== 'Enter') return;
              event.preventDefault();
              const draft = (labelDrafts[ruleKey] || '').trim();
              if (!draft) return;
              if (!labelPattern.test(draft)) {
                setInvalidLabels(previous => ({ ...previous, [ruleKey]: true }));
                return;
              }
              if (!labels.includes(draft)) editRule(kind, index, { label: [...labels, draft].join('; ') });
              setLabelDrafts(previous => ({ ...previous, [ruleKey]: '' }));
              setInvalidLabels(previous => ({ ...previous, [ruleKey]: false }));
            }}
            aria-label={`${title} label`} aria-invalid={invalidLabels[ruleKey] || undefined}
            title={invalidLabels[ruleKey] ? 'Use label format key=value, for example app=mysql' : undefined} />
          {labels.length > 2 && <details className="hbdr-resource-label-overflow">
            <summary aria-label={`Show all ${labels.length} labels`}>+{labels.length - 2} more <span aria-hidden="true">▾</span></summary>
            <ul className="hbdr-resource-filter-dependencies-menu hbdr-resource-matches-list">
              {labels.map(label => <li key={label}><span>{label}</span><button type="button" onClick={() => editRule(kind, index, { label: labels.filter(item => item !== label).join('; ') })} aria-label={`Remove label ${label}`}>×</button></li>)}
            </ul>
          </details>}
        </div> : <>
          <label className="hbdr-resource-filter-field"><select value={rule.resource || ''} onChange={event => editRule(kind, index, { resource: event.target.value, names: [] })} aria-label={`${title} kind`}><option value="">Choose resource type</option>{resources.map(item => <option key={item.key} value={item.kind || item.label}>{item.label}</option>)}</select></label>
          <details className="hbdr-resource-object-picker">
            <summary aria-label={`${title} objects`}><span>{(rule.names || []).length ? <>{(rule.names || []).slice(0, 2).map(name => <em key={name}>{name}</em>)}{(rule.names || []).length > 2 && <i>+{(rule.names || []).length - 2} more</i>}</> : <small>Select objects</small>}</span><b>▾</b></summary>
            <div className="hbdr-resource-object-picker-menu">
              {(resources.find(item => (item.kind || item.label) === rule.resource)?.names || []).map(name => <label key={name}><input type="checkbox" checked={(rule.names || []).includes(name)} onChange={event => editRule(kind, index, { names: event.target.checked ? [...(rule.names || []), name] : (rule.names || []).filter(item => item !== name) })} /><span>{name}</span></label>)}
              {!(resources.find(item => (item.kind || item.label) === rule.resource)?.names || []).length && <small>No objects found</small>}
            </div>
          </details>
        </>}
        {rule.mode === 'label' ? renderMatchingObjects(rule.label || '') : <details className="hbdr-resource-filter-dependencies-picker"><summary><span className="hbdr-resource-filter-dependencies">{rule.dependencies?.filter(item => item.selected !== false).length ? <>{rule.dependencies.filter(item => item.selected !== false).slice(0, 2).map(item => <em key={`${item.kind}/${item.name}`}>{item.kind}/{item.name}</em>)}{rule.dependencies.filter(item => item.selected !== false).length > 2 && <i>+{rule.dependencies.filter(item => item.selected !== false).length - 2} more</i>}</> : <small>—</small>}</span><b>▾</b></summary>{(rule.dependencies || []).length > 0 && <div className="hbdr-resource-filter-dependencies-menu">{(rule.dependencies || []).map(item => <label key={`${item.kind}/${item.name}`}><input type="checkbox" checked={item.selected !== false} onChange={event => editRule(kind, index, { dependencies: (rule.dependencies || []).map(candidate => candidate.kind === item.kind && candidate.name === item.name ? { ...candidate, selected: event.target.checked } : candidate) })} /><span>{item.kind}/{item.name}</span></label>)}</div>}</details>}
        {!rule.dependency && <button type="button" className="hbdr-resource-filter-remove-rule" onClick={() => removeRule(kind, index)} aria-label={`Remove ${title} rule`} title="Remove rule"><Trash2 size={14} strokeWidth={1.8} /></button>}
        </div>;
      })}
    </section>;
  };
  return <div className={`hbdr-scoped-resource-selector hbdr-protection-resource-editor ${compact ? 'is-compact' : ''}`}>
    <div className="hbdr-scoped-resource-summary">
      <div className="hbdr-scoped-resource-summary-icon"><Layers3 size={17} /></div>
      <div><strong>{loading ? 'Loading custom resources' : custom ? 'Custom resource filters' : 'Default scope'}</strong><span>{loading ? 'Reading namespace resource types…' : custom ? 'Include and Exclude rules control the protected objects.' : 'All namespace-scoped resources are included; cluster-scoped resources are excluded.'}</span></div>
      <div className="hbdr-scoped-resource-mode">
        <button type="button" className={!custom ? 'is-active' : ''} aria-pressed={!custom} onClick={() => changeMode('all')} disabled={loading || disabled}>Default</button>
        <button type="button" className={custom || loading ? 'is-active' : ''} aria-pressed={custom} onClick={() => void selectCustom()} disabled={loading || disabled || Boolean(customUnavailableReason)} aria-busy={loading}>{loading && <LoaderCircle size={12} className="animate-spin" />}Custom</button>
      </div>
    </div>
    {customUnavailableReason && <p className="hbdr-resource-scope-hint">{customUnavailableReason}</p>}
    {custom && !customUnavailableReason && !resourceSelectionValid(value) && <p className="hbdr-resource-scope-hint is-warning" role="alert">Add at least one non-empty Include or Exclude rule to continue.</p>}
    {loadError && <p className="hbdr-resource-scope-warning" role="alert">{loadError}</p>}
    {custom && !customUnavailableReason && <>
      <p className="hbdr-resource-scope-hint">Add Include or Exclude rules. New resource types remain protected unless explicitly excluded.</p>
      {renderRules('includeRules', 'Include filters', 'Multiple Include rules are combined with OR. Labels within one rule use AND.')}
      {renderRules('excludeRules', 'Exclude filters', 'Multiple Exclude rules are combined with OR and applied after Include rules.')}
    </>}
  </div>;
}

function RestoreResourceSelector({ detailedRestore = false, value, onChange, namespaceResources, purpose, compact = false, customResourcesLoaded = true, onRequestCustomResources, disabled = false }: Props) {
  const [customLoading, setCustomLoading] = useState(false);
  const [customRequested, setCustomRequested] = useState(false);
  const custom = value.mode !== 'all';
  const selectedCount = value.namespaceScoped.length;
  const exclusionDraft = useRef<string[]>([]);
  useEffect(() => { if (custom) exclusionDraft.current = value.namespaceScoped; }, [custom, value.namespaceScoped]);
  const customSelection = (namespaceScoped: string[]): ScopedResourceSelection => ({ mode: 'exclude', namespaceScoped: [...namespaceScoped].sort(), clusterScoped: [] });
  const setAll = () => onChange({ mode: 'all', namespaceScoped: [], clusterScoped: [] });
  const selectCustom = async () => {
    if (customLoading || disabled || (detailedRestore && custom)) return;
    if (!customResourcesLoaded && onRequestCustomResources) {
      setCustomLoading(true);
      try {
        if (!await onRequestCustomResources()) return;
        setCustomRequested(true);
        return;
      } finally {
        setCustomLoading(false);
      }
    }
    onChange(customSelection(detailedRestore ? exclusionDraft.current : []));
  };
  useEffect(() => {
    if (!customRequested || !customResourcesLoaded) return;
    setCustomRequested(false);
    onChange(customSelection(detailedRestore ? exclusionDraft.current : []));
  }, [customRequested, customResourcesLoaded, namespaceResources, onChange, purpose]);
  const updateNamespace = (key: string) => onChange(customSelection(toggle(value.namespaceScoped, key)));
  const allSelected = namespaceResources.length > 0 && namespaceResources.every(item => value.namespaceScoped.includes(item.key));
  const partiallySelected = !allSelected && namespaceResources.some(item => value.namespaceScoped.includes(item.key));
  const toggleAll = () => onChange(customSelection(allSelected ? [] : namespaceResources.map(item => item.key)));
  return <div className={`hbdr-scoped-resource-selector ${compact ? 'is-compact' : ''}`}>
    <div className="hbdr-scoped-resource-summary">
      <div className="hbdr-scoped-resource-summary-icon"><Layers3 size={17} /></div>
      <div><strong>{customLoading ? 'Loading custom resources' : custom ? `${selectedCount} resource types excluded` : 'Default scope'}</strong><span>{customLoading ? 'The scope panels will update automatically.' : custom ? `Checked resource types will be excluded from ${purpose === 'backup' ? 'protection' : 'restore'}.` : `All namespace-scoped resources are included; cluster-scoped resources are excluded.`}</span></div>
      <div className="hbdr-scoped-resource-mode">
        <button type="button" className={!custom ? 'is-active' : ''} onClick={setAll} disabled={customLoading || disabled}>Default</button>
        <button type="button" className={custom || customLoading ? 'is-active' : ''} onClick={() => void selectCustom()} disabled={customLoading || disabled} aria-busy={customLoading || disabled}>
          {customLoading && <LoaderCircle size={12} className="animate-spin" />}Custom
        </button>
      </div>
    </div>
    {detailedRestore && custom && value.namespaceScoped.some(key => ['persistentvolumeclaims','secrets','configmaps'].includes(key)) && <p className="hbdr-restore-scope-warning"><AlertTriangle size={14}/>Excluding PVCs, Secrets or ConfigMaps may leave the restored application without its data or required configuration.</p>}
    {(customLoading || (custom && customResourcesLoaded)) && <section className="hbdr-resource-type-table">
      <header className="hbdr-resource-type-head">
        <div><button type="button" className={`hbdr-scoped-resource-select-all ${allSelected ? 'is-selected' : ''} ${partiallySelected ? 'is-partial' : ''}`} onClick={toggleAll} aria-label={allSelected ? 'Clear exclusions' : 'Exclude all resources'}>{allSelected ? <Check size={11} strokeWidth={3} /> : partiallySelected ? <Minus size={11} strokeWidth={3} /> : null}</button><span><strong>Resources to exclude</strong><small>{customLoading ? 'Loading' : `${value.namespaceScoped.length}/${namespaceResources.length}`}</small></span></div>
        <strong>Objects</strong>
        <strong>{detailedRestore ? 'Restore' : 'Type'}</strong>
      </header>
      <div className="hbdr-resource-type-body">
        {customLoading ? <div className="hbdr-scoped-resource-loading" role="status"><LoaderCircle size={18} className="animate-spin" /><strong>Discovering resource types</strong><span>Reading actual object dependencies…</span></div> : namespaceResources.map(item => {
          const selected = value.namespaceScoped.includes(item.key);
          const transient = item.key === 'events' || item.key === 'events.events.k8s.io';
          return <div className={`hbdr-resource-type-row ${selected ? 'is-selected' : ''}`} key={item.key}>
            <button type="button" className="hbdr-resource-namespace-cell" onClick={() => updateNamespace(item.key)} title={item.detail || item.key}>
              <i className="hbdr-scoped-resource-check">{selected && <Check size={11} strokeWidth={3} />}</i>
              <span><strong>{item.label}</strong><small>{item.detail || item.key}{detailedRestore && item.key === 'persistentvolumeclaims' ? ' · Volume' : ''}</small></span>
              {transient && <em className="hbdr-resource-dependency-badge">Transient</em>}
            </button>
            <span>{item.count ?? '—'}</span>
            <span className={detailedRestore ? 'hbdr-restore-result' : ''}>{detailedRestore ? <>{selected ? <Minus size={13}/> : <Check size={13}/>} {selected ? 'Excluded' : 'Included'}</> : transient ? 'Transient' : item.key === 'persistentvolumeclaims' ? 'Persistent data' : 'Kubernetes resource'}</span>
          </div>;
        })}
        {!customLoading && namespaceResources.length === 0 && <p>No namespace resources found.</p>}
      </div>
      <footer>{purpose === 'restore' ? 'Checked resource types are excluded from this restore.' : 'Checked resource types are excluded; new resource types are protected by default.'}</footer>
    </section>}
  </div>;
}
