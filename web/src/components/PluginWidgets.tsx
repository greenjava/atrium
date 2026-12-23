import { Link } from 'react-router-dom';
import type { PluginWidget, WidgetElement } from '../api';
import { useI18n } from '../i18n';

function toneClass(tone?: string): string {
  switch (tone) {
    case 'success':
      return 'badge badge-accent';
    case 'warning':
      return 'badge widget-badge-warning';
    case 'error':
      return 'badge widget-badge-error';
    default:
      return 'badge';
  }
}

function renderElement(element: WidgetElement, index: number) {
  switch (element.type) {
    case 'heading':
      return <h3 key={index}>{element.text}</h3>;
    case 'text':
      return (
        <p key={index} className="widget-text">
          {element.text}
        </p>
      );
    case 'badge':
      return (
        <span key={index} className={toneClass(element.tone)}>
          {element.label}
        </span>
      );
    case 'stat':
      return (
        <div key={index} className="widget-stat">
          <span className="metadata">{element.label}</span>
          <strong>{element.value}</strong>
        </div>
      );
    case 'list':
      return (
        <ul key={index} className="widget-list">
          {(element.items ?? []).map((item) => (
            <li key={item}>{item}</li>
          ))}
        </ul>
      );
    case 'link': {
      const href = element.href ?? '/';
      if (href.startsWith('/')) {
        return (
          <Link key={index} to={href}>
            {element.label}
          </Link>
        );
      }
      return (
        <a key={index} href={href} target="_blank" rel="noreferrer">
          {element.label}
        </a>
      );
    }
    case 'divider':
      return <hr key={index} />;
    default:
      return null;
  }
}

export function PluginWidgets({ widgets }: { widgets: PluginWidget[] }) {
  const { t } = useI18n();
  if (widgets.length === 0) return null;
  return (
    <section className="widget-grid" aria-label={t('widgets.region')}>
      {widgets.map((widget) => (
        <article key={`${widget.plugin_id}:${widget.widget_id}`} className="card stack widget-card">
          <div className="widget-head">
            <h2>{widget.title}</h2>
            <span className="metadata">{widget.plugin_name}</span>
          </div>
          {widget.elements.map(renderElement)}
        </article>
      ))}
    </section>
  );
}
