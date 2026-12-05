package ui

import (
	"slices"
	"strings"
)

// yamlNode is what may be written at a place of a YAML text: the keys of
// the mapping there, in the order they are offered, each with what is
// under it, and what a scalar there may be. A sequence's items are at the
// place of the sequence: a path through the text names no item.
type yamlNode struct {
	order  []string
	keys   map[string]*yamlNode
	values []string
	open   bool   // something is under it that is not known here
	ref    string // in a schema: the shared node it stands for
}

// child is the node of key under n, made when it is not there.
func (n *yamlNode) child(key string) *yamlNode {
	if c := n.keys[key]; c != nil {
		return c
	}
	if n.keys == nil {
		n.keys = map[string]*yamlNode{}
	}
	c := &yamlNode{}
	n.keys[key] = c
	n.order = append(n.order, key)
	return c
}

// yamlUnquote is a key as it is named: without the quotes it is written in.
func yamlUnquote(s string) string {
	if len(s) >= 2 && (s[0] == '"' || s[0] == '\'') && s[len(s)-1] == s[0] {
		return s[1 : len(s)-1]
	}
	return s
}

// yamlKeyTree reads the keys of a YAML text into a tree, as a chart's own
// values, whose keys are what its user's values may set. A key whose value
// is true or false may be either.
func yamlKeyTree(text string) *yamlNode {
	root := &yamlNode{}
	type level struct {
		col  int
		node *yamlNode
	}
	var stack []level
	block := -1
	for line := range strings.SplitSeq(text, "\n") {
		l := strings.TrimRight(line, "\r")
		if strings.TrimSpace(l) == "" {
			continue
		}
		col, dash, marker := yamlLead(l)
		if block >= 0 {
			if indent := len(l) - len(strings.TrimLeft(l, " ")); indent > block && !marker {
				continue
			}
			block = -1
		}
		if marker {
			stack = stack[:0]
			continue
		}
		k := yamlKeyEnd(l, col)
		if k < 0 {
			if rest := l[col:]; dash >= 0 && rest != "" && (rest[0] == '|' || rest[0] == '>') {
				if _, ok := yamlBlockHead(rest); ok {
					block = dash
				}
			}
			continue
		}
		for len(stack) > 0 && stack[len(stack)-1].col >= col {
			stack = stack[:len(stack)-1]
		}
		parent := root
		if len(stack) > 0 {
			parent = stack[len(stack)-1].node
		}
		n := parent.child(yamlUnquote(strings.TrimSpace(l[col:k])))
		stack = append(stack, level{col, n})
		switch v := strings.TrimSpace(l[k+1:]); {
		case v == "":
		case v[0] == '|' || v[0] == '>':
			if _, ok := yamlBlockHead(v); ok {
				block = col
			}
		default:
			if i := strings.Index(v, " #"); i >= 0 {
				v = strings.TrimSpace(v[:i])
			}
			if v == "true" || v == "false" {
				n.values = []string{"true", "false"}
			}
		}
	}
	return root
}

// yamlCursor is where the caret is in a YAML text, as completing what is
// typed there needs it.
type yamlCursor struct {
	path     []string // the keys the caret's line is under, the outermost first
	value    bool     // the caret is at a value, of key; else at a key
	key      string
	prefix   string   // what is typed of the word at the caret
	from     int      // where that word starts in the text
	siblings []string // the keys already written beside the caret's
	doc      string   // the document the caret is in
}

// yamlWord reports whether s is the start of a key as keys are completed:
// letters, digits and the marks names have.
func yamlWord(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("_.-/", c) >= 0) {
			return false
		}
	}
	return true
}

// yamlCursorAt reads where the caret is: at the end of a line, in a key
// that is being typed or after a key's colon and a space. Anywhere else
// there is nothing to complete.
func yamlCursorAt(text string, caret int) (yamlCursor, bool) {
	var cur yamlCursor
	if caret < 0 || caret > len(text) {
		return cur, false
	}
	ls := strings.LastIndexByte(text[:caret], '\n') + 1
	le := len(text)
	if i := strings.IndexByte(text[caret:], '\n'); i >= 0 {
		le = caret + i
	}
	if strings.TrimSpace(text[caret:le]) != "" {
		return cur, false
	}
	before := text[ls:caret]
	col, dash, marker := yamlLead(before)
	if marker {
		return cur, false
	}
	if k := yamlKeyEnd(before, col); k >= 0 {
		v := before[k+1:]
		prefix := strings.TrimLeft(v, " ")
		if v == "" || strings.ContainsAny(prefix, " \t#\"'[]{},|>&*!") {
			return cur, false
		}
		cur.value, cur.key, cur.prefix = true, yamlUnquote(strings.TrimSpace(before[col:k])), prefix
	} else {
		rest := before[col:]
		if rest == "" || !yamlWord(rest) {
			return cur, false
		}
		cur.prefix = rest
	}
	cur.from = caret - len(cur.prefix)

	// Up the text: a key left of the caret's is what it is under, and so
	// on from that one; the keys at the caret's own column, until then or
	// until the item the caret is in starts, are beside it.
	want, beside := col, dash < 0 && !cur.value
	docStart := 0
	for pos := ls; pos > 0; {
		pe := pos - 1
		ps := strings.LastIndexByte(text[:pe], '\n') + 1
		l := strings.TrimRight(text[ps:pe], "\r")
		pos = ps
		if strings.TrimSpace(l) == "" {
			continue
		}
		c, d, mark := yamlLead(l)
		if mark {
			docStart = pe + 1
			break
		}
		if want == 0 && !beside {
			continue // only the document's start is looked for
		}
		k := yamlKeyEnd(l, c)
		if k < 0 {
			continue
		}
		key := yamlUnquote(strings.TrimSpace(l[c:k]))
		switch {
		case c < want:
			cur.path = append(cur.path, key)
			want, beside = c, false
		case c == col && beside:
			cur.siblings = append(cur.siblings, key)
			beside = d < 0
		}
	}
	slices.Reverse(cur.path)
	docEnd := len(text)
	for pos := le; pos < len(text); {
		ns := pos + 1
		ne := len(text)
		if i := strings.IndexByte(text[ns:], '\n'); i >= 0 {
			ne = ns + i
		}
		if _, _, mark := yamlLead(strings.TrimRight(text[ns:ne], "\r")); mark {
			docEnd = ns
			break
		}
		pos = ne
	}
	cur.doc = text[docStart:docEnd]
	return cur, true
}

// yamlTopValue is the value of a key at the top of a document, "" without.
func yamlTopValue(doc, key string) string {
	for line := range strings.SplitSeq(doc, "\n") {
		if rest, ok := strings.CutPrefix(line, key+":"); ok {
			if i := strings.Index(rest, " #"); i >= 0 {
				rest = rest[:i]
			}
			return yamlUnquote(strings.TrimSpace(rest))
		}
	}
	return ""
}

// yamlChoice is one way to complete what is typed: what is shown of it,
// and what is written in place of what is typed.
type yamlChoice struct {
	label, insert string
}

// yamlMatch are those of names that what is typed may be the start of,
// then those it is only part of, once it is long enough to tell, without
// the ones in skip. A name typed in full is complete: nothing is offered
// then, so Tab does not make a longer name of it.
func yamlMatch(names []string, prefix string, skip []string) []string {
	if slices.Contains(names, prefix) {
		return nil
	}
	p := strings.ToLower(prefix)
	var starts, holds []string
	for _, name := range names {
		if slices.Contains(skip, name) {
			continue
		}
		switch low := strings.ToLower(name); {
		case strings.HasPrefix(low, p):
			starts = append(starts, name)
		case len(p) >= 3 && strings.Contains(low, p):
			holds = append(holds, name)
		}
	}
	return append(starts, holds...)
}

// yamlSchema is what a kind of YAML text may hold: its shared nodes by
// name, and the node of each root it knows.
type yamlSchema struct {
	defs  map[string]*yamlNode
	roots map[string]*yamlNode
	names []string // the roots, in the order they are offered
}

// node is n itself, or the shared node it stands for.
func (s *yamlSchema) node(n *yamlNode) *yamlNode {
	for range 8 {
		if n == nil || n.ref == "" {
			return n
		}
		n = s.defs[n.ref]
	}
	return nil
}

// at is the node at path under root, nil when the schema knows none.
func (s *yamlSchema) at(root *yamlNode, path []string) *yamlNode {
	n := s.node(root)
	for _, key := range path {
		if n == nil {
			return nil
		}
		n = s.node(n.keys[key])
	}
	return n
}

// parseYAMLSchema reads a schema as it is written below: keys by their
// indent, a key's value the values a scalar there may have, a | between
// them, or @name for a shared node, or + for something not known here. A
// line at the left names a shared node, as @name:, or a root and what is
// said of it, as Name: text.
func parseYAMLSchema(text string) (*yamlSchema, map[string]string) {
	s := &yamlSchema{defs: map[string]*yamlNode{}, roots: map[string]*yamlNode{}}
	said := map[string]string{}
	type level struct {
		col  int
		node *yamlNode
	}
	var stack []level
	for line := range strings.SplitSeq(text, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		col := len(line) - len(strings.TrimLeft(line, " "))
		key, value, _ := strings.Cut(strings.TrimSpace(line), ":")
		value = strings.TrimSpace(value)
		if col == 0 {
			n := &yamlNode{}
			if name, ok := strings.CutPrefix(key, "@"); ok {
				s.defs[name] = n
			} else {
				s.roots[key], said[key] = n, value
				s.names = append(s.names, key)
			}
			stack = append(stack[:0], level{0, n})
			continue
		}
		for len(stack) > 1 && stack[len(stack)-1].col >= col {
			stack = stack[:len(stack)-1]
		}
		n := stack[len(stack)-1].node.child(key)
		switch {
		case value == "+":
			n.open = true
		case strings.HasPrefix(value, "@"):
			n.ref = value[1:]
		case value != "":
			n.values = strings.Split(value, "|")
		}
		stack = append(stack, level{col, n})
	}
	return s, said
}

// kubeSchema is what the manifests of the kinds most often written hold,
// and kubeVersions the apiVersion of each. It is no whole schema of the
// cluster's: what it does not know is typed as before.
var kubeSchema, kubeVersions = func() (*yamlSchema, map[string]string) {
	s, versions := parseYAMLSchema(kubeSchemaText)
	// Every kind starts as every object does.
	for _, kind := range s.names {
		spec := s.roots[kind]
		root := &yamlNode{}
		root.child("apiVersion")
		root.child("kind")
		root.child("metadata").ref = "meta"
		for _, key := range spec.order {
			root.keys[key] = spec.keys[key]
			root.order = append(root.order, key)
		}
		s.roots[kind] = root
	}
	// A kind that is not known here, or none yet.
	other := &yamlNode{}
	other.child("apiVersion")
	other.child("kind")
	other.child("metadata").ref = "meta"
	other.child("spec").open = true
	other.child("data").open = true
	s.roots[""] = other
	return s, versions
}()

// kubeYAMLChoices completes a Kubernetes manifest: the keys of the kind
// its document says it is, and the values of the keys that have a few.
// namespaces are the cluster's, for an object's namespace.
func kubeYAMLChoices(namespaces func() []string) func(yamlCursor) []yamlChoice {
	return func(c yamlCursor) []yamlChoice {
		kind := yamlTopValue(c.doc, "kind")
		root := kubeSchema.roots[kind]
		if root == nil {
			root = kubeSchema.roots[""]
		}
		if c.value {
			var values []string
			switch top := len(c.path) == 0; {
			case top && c.key == "kind":
				values = kubeSchema.names
			case top && c.key == "apiVersion":
				if v := kubeVersions[kind]; v != "" {
					values = []string{v}
				}
				for _, k := range kubeSchema.names {
					if v := kubeVersions[k]; !slices.Contains(values, v) {
						values = append(values, v)
					}
				}
			case c.key == "namespace" && slices.Equal(c.path, []string{"metadata"}) && namespaces != nil:
				values = namespaces()
			default:
				if n := kubeSchema.at(root, append(slices.Clone(c.path), c.key)); n != nil {
					values = n.values
				}
			}
			return yamlValueChoices(values, c.prefix)
		}
		return yamlKeyChoices(kubeSchema, kubeSchema.at(root, c.path), c)
	}
}

// treeYAMLChoices completes a YAML text whose keys are those of another,
// as a chart's values are those of its own: tree gives that text's keys,
// and is asked each time, so it should remember its answer.
func treeYAMLChoices(tree func() *yamlNode) func(yamlCursor) []yamlChoice {
	plain := &yamlSchema{}
	return func(c yamlCursor) []yamlChoice {
		root := tree()
		if root == nil {
			return nil
		}
		if c.value {
			if n := plain.at(root, append(slices.Clone(c.path), c.key)); n != nil {
				return yamlValueChoices(n.values, c.prefix)
			}
			return nil
		}
		return yamlKeyChoices(plain, plain.at(root, c.path), c)
	}
}

// yamlKeyChoices are the keys of n that complete what is typed: a key
// with something under it ends at its colon, for the line after it, and
// another with a space after it, for its value.
func yamlKeyChoices(s *yamlSchema, n *yamlNode, c yamlCursor) []yamlChoice {
	if n == nil {
		return nil
	}
	var out []yamlChoice
	for _, name := range yamlMatch(n.order, c.prefix, c.siblings) {
		insert := name + ": "
		if ch := s.node(n.keys[name]); ch != nil && (ch.open || len(ch.order) > 0) {
			insert = name + ":"
		}
		out = append(out, yamlChoice{label: name, insert: insert})
	}
	return out
}

// yamlValueChoices are those of values that complete what is typed.
func yamlValueChoices(values []string, prefix string) []yamlChoice {
	var out []yamlChoice
	for _, v := range yamlMatch(values, prefix, nil) {
		out = append(out, yamlChoice{label: v, insert: v})
	}
	return out
}

// yamlIndentAfter is the indent of the line that Enter starts after
// before, the text up to the caret: that of the caret's line, past the
// dashes of an item, and a step deeper after a key with nothing after its
// colon or the head of a block scalar.
func yamlIndentAfter(before string) string {
	line := before[strings.LastIndexByte(before, '\n')+1:]
	col, _, marker := yamlLead(line)
	if marker {
		return ""
	}
	rest := strings.TrimRight(line[min(col, len(line)):], " ")
	if i := strings.Index(rest, " #"); i >= 0 {
		rest = strings.TrimRight(rest[:i], " ")
	}
	if rest == "" {
		// A line with nothing on it, or a dash alone: the next is as far in
		// as this one is.
		return strings.Repeat(" ", len(line)-len(strings.TrimLeft(line, " ")))
	}
	deeper := strings.HasSuffix(rest, ":")
	if !deeper {
		if k := yamlKeyEnd(line, col); k >= 0 {
			v := strings.TrimSpace(line[k+1:])
			if v != "" && (v[0] == '|' || v[0] == '>') {
				_, deeper = yamlBlockHead(v)
			}
		}
	}
	if deeper {
		col += 2
	}
	return strings.Repeat(" ", col)
}

// kubeSchemaText is the schema of kubeSchema, as parseYAMLSchema reads it.
const kubeSchemaText = `
@meta:
  name:
  namespace:
  labels: +
  annotations: +
  generateName:
  finalizers: +
  ownerReferences: +
@selector:
  matchLabels: +
  matchExpressions:
    key:
    operator: In|NotIn|Exists|DoesNotExist
    values: +
@keyRef:
  name:
  key:
  optional: true|false
@probe:
  httpGet:
    path:
    port:
    scheme: HTTP|HTTPS
    httpHeaders:
      name:
      value:
  tcpSocket:
    port:
  exec:
    command: +
  grpc:
    port:
    service:
  initialDelaySeconds:
  periodSeconds:
  timeoutSeconds:
  successThreshold:
  failureThreshold:
@securityContext:
  runAsUser:
  runAsGroup:
  runAsNonRoot: true|false
  fsGroup:
  privileged: true|false
  allowPrivilegeEscalation: true|false
  readOnlyRootFilesystem: true|false
  capabilities:
    add: +
    drop: +
  seccompProfile:
    type: RuntimeDefault|Localhost|Unconfined
@container:
  name:
  image:
  imagePullPolicy: IfNotPresent|Always|Never
  command: +
  args: +
  workingDir:
  ports:
    name:
    containerPort:
    hostPort:
    protocol: TCP|UDP|SCTP
  env:
    name:
    value:
    valueFrom:
      secretKeyRef: @keyRef
      configMapKeyRef: @keyRef
      fieldRef:
        fieldPath:
      resourceFieldRef:
        resource:
        containerName:
  envFrom:
    prefix:
    configMapRef:
      name:
      optional: true|false
    secretRef:
      name:
      optional: true|false
  resources:
    requests:
      cpu:
      memory:
      ephemeral-storage:
    limits:
      cpu:
      memory:
      ephemeral-storage:
  volumeMounts:
    name:
    mountPath:
    subPath:
    readOnly: true|false
  livenessProbe: @probe
  readinessProbe: @probe
  startupProbe: @probe
  lifecycle:
    postStart:
      exec:
        command: +
    preStop:
      exec:
        command: +
  securityContext: @securityContext
  stdin: true|false
  tty: true|false
  terminationMessagePolicy: File|FallbackToLogsOnError
@podSpec:
  containers: @container
  initContainers: @container
  volumes:
    name:
    emptyDir:
      medium: Memory
      sizeLimit:
    configMap:
      name:
      items:
        key:
        path:
      defaultMode:
      optional: true|false
    secret:
      secretName:
      items:
        key:
        path:
      defaultMode:
      optional: true|false
    persistentVolumeClaim:
      claimName:
      readOnly: true|false
    hostPath:
      path:
      type: Directory|DirectoryOrCreate|File|FileOrCreate|Socket
    projected:
      sources: +
  restartPolicy: Always|OnFailure|Never
  serviceAccountName:
  automountServiceAccountToken: true|false
  nodeSelector: +
  nodeName:
  affinity:
    nodeAffinity: +
    podAffinity: +
    podAntiAffinity: +
  tolerations:
    key:
    operator: Exists|Equal
    value:
    effect: NoSchedule|PreferNoSchedule|NoExecute
    tolerationSeconds:
  imagePullSecrets:
    name:
  hostNetwork: true|false
  hostPID: true|false
  dnsPolicy: ClusterFirst|ClusterFirstWithHostNet|Default|None
  hostname:
  subdomain:
  terminationGracePeriodSeconds:
  activeDeadlineSeconds:
  priorityClassName:
  runtimeClassName:
  securityContext: @securityContext
  topologySpreadConstraints:
    maxSkew:
    topologyKey:
    whenUnsatisfiable: DoNotSchedule|ScheduleAnyway
    labelSelector: @selector
@template:
  metadata: @meta
  spec: @podSpec
@pvcSpec:
  accessModes: +
  storageClassName:
  volumeMode: Filesystem|Block
  volumeName:
  resources:
    requests:
      storage:
  selector: @selector
@jobSpec:
  template: @template
  completions:
  parallelism:
  backoffLimit:
  activeDeadlineSeconds:
  ttlSecondsAfterFinished:
  completionMode: NonIndexed|Indexed
  suspend: true|false
@ingressBackend:
  service:
    name:
    port:
      number:
      name:
@policyRule:
  apiGroups: +
  resources: +
  verbs: +
  resourceNames: +
  nonResourceURLs: +
@roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role|ClusterRole
  name:
@subject:
  kind: ServiceAccount|User|Group
  name:
  namespace:
  apiGroup: rbac.authorization.k8s.io
@netPeer:
  podSelector: @selector
  namespaceSelector: @selector
  ipBlock:
    cidr:
    except: +
@netPort:
  port:
  endPort:
  protocol: TCP|UDP|SCTP
Deployment: apps/v1
  spec:
    replicas:
    selector: @selector
    template: @template
    strategy:
      type: RollingUpdate|Recreate
      rollingUpdate:
        maxSurge:
        maxUnavailable:
    minReadySeconds:
    revisionHistoryLimit:
    progressDeadlineSeconds:
    paused: true|false
Service: v1
  spec:
    type: ClusterIP|NodePort|LoadBalancer|ExternalName
    selector: +
    ports:
      name:
      port:
      targetPort:
      nodePort:
      protocol: TCP|UDP|SCTP
      appProtocol:
    clusterIP:
    externalName:
    externalTrafficPolicy: Cluster|Local
    internalTrafficPolicy: Cluster|Local
    sessionAffinity: None|ClientIP
    loadBalancerClass:
    publishNotReadyAddresses: true|false
    ipFamilyPolicy: SingleStack|PreferDualStack|RequireDualStack
ConfigMap: v1
  data: +
  binaryData: +
  immutable: true|false
Secret: v1
  type: Opaque|kubernetes.io/tls|kubernetes.io/dockerconfigjson|kubernetes.io/basic-auth|kubernetes.io/ssh-auth
  data: +
  stringData: +
  immutable: true|false
Ingress: networking.k8s.io/v1
  spec:
    ingressClassName:
    defaultBackend: @ingressBackend
    tls:
      hosts: +
      secretName:
    rules:
      host:
      http:
        paths:
          path:
          pathType: Prefix|Exact|ImplementationSpecific
          backend: @ingressBackend
Pod: v1
  spec: @podSpec
StatefulSet: apps/v1
  spec:
    replicas:
    serviceName:
    selector: @selector
    template: @template
    volumeClaimTemplates:
      metadata: @meta
      spec: @pvcSpec
    updateStrategy:
      type: RollingUpdate|OnDelete
      rollingUpdate:
        partition:
    podManagementPolicy: OrderedReady|Parallel
    persistentVolumeClaimRetentionPolicy:
      whenDeleted: Retain|Delete
      whenScaled: Retain|Delete
    minReadySeconds:
    revisionHistoryLimit:
DaemonSet: apps/v1
  spec:
    selector: @selector
    template: @template
    updateStrategy:
      type: RollingUpdate|OnDelete
      rollingUpdate:
        maxUnavailable:
        maxSurge:
    minReadySeconds:
    revisionHistoryLimit:
Job: batch/v1
  spec: @jobSpec
CronJob: batch/v1
  spec:
    schedule:
    timeZone:
    concurrencyPolicy: Allow|Forbid|Replace
    suspend: true|false
    startingDeadlineSeconds:
    successfulJobsHistoryLimit:
    failedJobsHistoryLimit:
    jobTemplate:
      metadata: @meta
      spec: @jobSpec
Namespace: v1
PersistentVolumeClaim: v1
  spec: @pvcSpec
PersistentVolume: v1
  spec:
    capacity:
      storage:
    accessModes: +
    persistentVolumeReclaimPolicy: Retain|Delete|Recycle
    storageClassName:
    volumeMode: Filesystem|Block
    hostPath:
      path:
      type: Directory|DirectoryOrCreate|File|FileOrCreate|Socket
    nfs:
      server:
      path:
    local:
      path:
    nodeAffinity: +
ServiceAccount: v1
  automountServiceAccountToken: true|false
  imagePullSecrets:
    name:
  secrets:
    name:
Role: rbac.authorization.k8s.io/v1
  rules: @policyRule
RoleBinding: rbac.authorization.k8s.io/v1
  roleRef: @roleRef
  subjects: @subject
ClusterRole: rbac.authorization.k8s.io/v1
  rules: @policyRule
  aggregationRule: +
ClusterRoleBinding: rbac.authorization.k8s.io/v1
  roleRef: @roleRef
  subjects: @subject
HorizontalPodAutoscaler: autoscaling/v2
  spec:
    scaleTargetRef:
      apiVersion:
      kind: Deployment|StatefulSet
      name:
    minReplicas:
    maxReplicas:
    metrics:
      type: Resource|Pods|Object|External|ContainerResource
      resource:
        name: cpu|memory
        target:
          type: Utilization|AverageValue|Value
          averageUtilization:
          averageValue:
    behavior: +
NetworkPolicy: networking.k8s.io/v1
  spec:
    podSelector: @selector
    policyTypes: +
    ingress:
      from: @netPeer
      ports: @netPort
    egress:
      to: @netPeer
      ports: @netPort
PodDisruptionBudget: policy/v1
  spec:
    minAvailable:
    maxUnavailable:
    selector: @selector
`
