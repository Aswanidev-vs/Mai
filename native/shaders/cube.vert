#version 450

layout(location = 0) in vec3 inPos;
layout(location = 1) in vec3 inColor;

layout(location = 0) out vec3 fragColor;

layout(set = 0, binding = 0) uniform Scene
{
    mat4 mvp;
};

void main()
{
    gl_Position = mvp * vec4(inPos, 1.0);
    fragColor = inColor;
}
