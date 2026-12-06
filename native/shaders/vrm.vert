#version 450

// Skinned VRM vertex stage: linear-blend skinning with up to four influences.

layout(location = 0) in vec3 inPos;
layout(location = 1) in vec3 inNormal;
layout(location = 2) in vec2 inUV;
layout(location = 3) in uvec4 inJoints;
layout(location = 4) in vec4 inWeights;

layout(location = 0) out vec2 fragUV;
layout(location = 1) out vec3 fragNormal;

layout(set = 0, binding = 0) uniform Scene
{
    mat4 viewProj;
};

// Joint palette: jointMatrix = globalTransform(joint) * inverseBindMatrix.
layout(set = 0, binding = 1) uniform Bones
{
    mat4 joints[256];
};

void main()
{
    mat4 skin = joints[inJoints.x] * inWeights.x
              + joints[inJoints.y] * inWeights.y
              + joints[inJoints.z] * inWeights.z
              + joints[inJoints.w] * inWeights.w;
    vec4 pos = skin * vec4(inPos, 1.0);
    gl_Position = viewProj * pos;
    fragUV = inUV;
    fragNormal = mat3(skin) * inNormal;
}
