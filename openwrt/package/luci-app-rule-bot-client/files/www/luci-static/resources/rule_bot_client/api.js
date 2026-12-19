'use strict';
'require rpc';
'require fs';
'require request';
'require ui';
'require baseclass';

function declare(method, params) {
	return rpc.declare({ object: 'luci.rule_bot_client', method: method, params: params, reject: true });
}

const helper = '/usr/libexec/rule-bot-client-openwrt';
const calls = {
	config: declare('config'),
	configEdit: declare('config_edit'),
	status: declare('summary'),
	details: declare('status'),
	probe: declare('probe', [ 'id' ]),
	domains: declare('domains', [ 'query', 'offset', 'limit', 'cursor' ]),
	logs: declare('logs'),
	upgrade: declare('upgrade'),
	updateStatus: declare('update_status'),
	updateCheck: declare('update_check'),
	updateConfig: declare('update_config', [ 'enabled' ]),
	updateStart: declare('update_start'),
	save: declare('save', [ 'payload' ]),
	clear: declare('clear', [ 'confirm', 'storage_id' ]),
	restoreUpload: declare('restore_upload', [ 'id' ]),
	service: declare('service', [ 'action' ])
};

function checked(promise) {
	return Promise.resolve(promise).then(function(result) {
		if (!result || typeof result !== 'object')
			throw new Error(_('Rule-Bot Client backend error'));
		if (result.ok === false) {
			const messages = {
				config_conflict: _('Settings have changed. Reload this page and review your changes before saving again.'),
				storage_changed: _('The results file changed. Refresh the list and try again.'),
				busy: _('Another operation is in progress. Try again shortly.')
			};
			const error = new Error(messages[result.error_code] || _('Operation failed'));
			error.detail = result.error || _('Rule-Bot Client backend error');
			error.code = result.error_code || 'backend_error';
			throw error;
		}
		return result;
	});
}

function errorNodes(error) {
	const summary = (error && error.message) || _('Operation failed');
	const detail = error && error.detail;
	const nodes = [ E('p', {}, [ summary ]) ];
	if (detail && detail !== summary)
		nodes.push(E('pre', { class: 'rbc-output' }, [ detail ]));
	return nodes;
}

function detailNode(summary, detail) {
	return E('details', {}, [
		E('summary', {}, [ summary ]),
		E('pre', { class: 'rbc-output', tabindex: 0 }, [ String(detail) ])
	]);
}

function notifyError(error) {
	const message = E('div', {}, errorNodes(error));
	if (ui.addTimeLimitedNotification)
		ui.addNotification(null, message, 'error');
	else
		ui.addNotification(null, message, 0, 'error');
}

function download(filename, content, mime) {
	const blob = content instanceof Blob ? content : new Blob([ content ], { type: mime });
	const url = URL.createObjectURL(blob);
	const anchor = E('a', { href: url, download: filename });
	document.body.appendChild(anchor);
	anchor.click();
	anchor.remove();
	setTimeout(function() { URL.revokeObjectURL(url); }, 1000);
}

return baseclass.extend({
	notifyError: notifyError,
	errorNodes: errorNodes,
	detailNode: detailNode,
	download: download,
	config: function() { return checked(calls.config()); },
	configEdit: function() { return checked(calls.configEdit()); },
	status: function() { return checked(calls.status()); },
	details: function() { return checked(calls.details()); },
	probe: function(id) { return checked(calls.probe(id)); },
	domains: function(query, offset, limit, cursor = 'start') { return checked(calls.domains(query, offset, limit, cursor)); },
	exportDomains: async function() {
		const data = await fs.exec_direct(helper, [ 'export_stream' ], 'blob');
		// The helper returns either the raw domain file or a JSON error.
		if (await data.slice(0, 1).text() === '{') {
			await checked(JSON.parse(await data.text()));
			throw new Error(_('Rule-Bot Client backend error'));
		}
		download('rule-bot-client-domains.txt', data);
	},
	logs: function() { return checked(calls.logs()); },
	backup: function(configOnly) {
		return checked(fs.exec_direct(helper, [ configOnly ? 'backup_config' : 'backup_download' ], 'json'));
	},
	upgrade: function() { return checked(calls.upgrade()); },
	updateStatus: function() { return checked(calls.updateStatus()); },
	updateCheck: function() { return checked(calls.updateCheck()); },
	updateConfig: function(enabled) { return checked(calls.updateConfig(enabled)); },
	updateStart: function() { return checked(calls.updateStart()); },
	save: function(payload) { return checked(calls.save(payload)); },
	clear: function(storageID) { return checked(calls.clear('CLEAR', storageID)); },
	restore: async function(file) {
		if (file.size > 4 * 1024 * 1024)
			throw new Error(_('Backup exceeds 4 MiB'));
		const id = Array.from(crypto.getRandomValues(new Uint8Array(8)), byte => byte.toString(16).padStart(2, '0')).join('');
		const data = new FormData();
		data.append('sessionid', rpc.getSessionID());
		data.append('filename', '/var/run/rule-bot-client/rpc/restore-' + id + '.tgz');
		data.append('filedata', file);
		const response = await request.post(L.env.cgi_base + '/cgi-upload', data, { timeout: 0 });
		const result = response.json();
		if (!response.ok || result.failure || result.size !== file.size)
			throw new Error(result.message || _('Upload failed'));
		return checked(calls.restoreUpload(id));
	},
	service: function(action) { return checked(calls.service(action)); }
});
