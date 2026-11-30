'use strict';
'require rpc';
'require fs';
'require request';
'require ui';
'require baseclass';

const calls = {
	config: rpc.declare({ object: 'luci.rule_bot_client', method: 'config' }),
	status: rpc.declare({ object: 'luci.rule_bot_client', method: 'status' }),
	probe: rpc.declare({ object: 'luci.rule_bot_client', method: 'probe', params: [ 'id' ] }),
	domains: rpc.declare({ object: 'luci.rule_bot_client', method: 'domains', params: [ 'query', 'offset', 'limit' ] }),
	logs: rpc.declare({ object: 'luci.rule_bot_client', method: 'logs' }),
	upgrade: rpc.declare({ object: 'luci.rule_bot_client', method: 'upgrade' }),
	updateStatus: rpc.declare({ object: 'luci.rule_bot_client', method: 'update_status' }),
	updateCheck: rpc.declare({ object: 'luci.rule_bot_client', method: 'update_check' }),
	updateConfig: rpc.declare({ object: 'luci.rule_bot_client', method: 'update_config', params: [ 'enabled' ] }),
	updateStart: rpc.declare({ object: 'luci.rule_bot_client', method: 'update_start' }),
	save: rpc.declare({ object: 'luci.rule_bot_client', method: 'save', params: [ 'payload' ] }),
	clear: rpc.declare({ object: 'luci.rule_bot_client', method: 'clear', params: [ 'confirm' ] }),
	restoreUpload: rpc.declare({ object: 'luci.rule_bot_client', method: 'restore_upload', params: [ 'id' ] }),
	service: rpc.declare({ object: 'luci.rule_bot_client', method: 'service', params: [ 'action' ] })
};

function checked(promise) {
	return Promise.resolve(promise).then(function(result) {
		if (result && result.ok === false) {
			const error = new Error(_('Operation failed'));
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
	const nodes = [ E('p', {}, summary) ];
	if (detail && detail !== summary)
		nodes.push(detailNode(_('Technical details'), detail));
	return nodes;
}

function detailNode(summary, detail) {
	return E('details', {}, [
		E('summary', {}, summary),
		E('pre', { style: 'white-space: pre-wrap' }, String(detail))
	]);
}

function notifyError(error) {
	ui.addNotification(null, E('div', {}, errorNodes(error)), 'error');
}

function download(filename, content, mime) {
	const blob = new Blob([ content ], { type: mime });
	const url = URL.createObjectURL(blob);
	const anchor = E('a', { href: url, download: filename });
	document.body.appendChild(anchor);
	anchor.click();
	anchor.remove();
	setTimeout(function() { URL.revokeObjectURL(url); }, 1000);
}

calls.configEdit = rpc.declare({ object: 'luci.rule_bot_client', method: 'config_edit' });

return baseclass.extend({
	notifyError: notifyError,
	errorNodes: errorNodes,
	detailNode: detailNode,
	download: download,
	config: function() { return checked(calls.config()); },
	configEdit: function() { return checked(calls.configEdit()); },
	status: function() { return checked(calls.status()); },
	probe: function(id) { return checked(calls.probe(id)); },
	domains: function(query, offset, limit) { return checked(calls.domains(query || '', offset || 0, limit || 100)); },
	exportDomains: function() { return checked(fs.exec_direct('/usr/libexec/rule-bot-client-openwrt', [ 'export' ], 'json')); },
	logs: function() { return checked(calls.logs()); },
	backup: function() { return checked(fs.exec_direct('/usr/libexec/rule-bot-client-openwrt', [ 'backup_download' ], 'json')); },
	upgrade: function() { return checked(calls.upgrade()); },
	updateStatus: function() { return checked(calls.updateStatus()); },
	updateCheck: function() { return checked(calls.updateCheck()); },
	updateConfig: function(enabled) { return checked(calls.updateConfig(enabled)); },
	updateStart: function() { return checked(calls.updateStart()); },
	save: function(payload) { return checked(calls.save(payload)); },
	clear: function() { return checked(calls.clear('CLEAR')); },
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
